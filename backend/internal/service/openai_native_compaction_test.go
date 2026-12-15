//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestNativeCompactCheckpointReconciliation(t *testing.T) {
	const good = `{"type":"compaction","id":"c1","encrypted_content":"opaque"}`
	const blank = `{"type":"compaction","id":"c1","encrypted_content":"  ","summary":"keep","vendor":42}`
	const alias = `{"type":"compaction_summary","id":"c1","encrypted_content":"opaque"}`
	const other = `{"type":"vendor_output","content":"compaction","n":9007199254740993}`
	for _, tc := range []struct {
		name, added, done, terminal string
		valid                       bool
	}{
		{"added_only", good, "", "", true}, {"done_only", "", good, other, true},
		{"terminal_only", "", "", alias, true}, {"terminal_placeholder", blank, good, blank, true},
		{"provisional_only", `{"type":"compaction","status":"in_progress","encrypted_content":"opaque"}`, "", "", false},
		{"matching", good, good, good, true}, {"no_blob", blank, "", blank, false},
		{"reasoning_is_not_compaction", "", "", `{"type":"reasoning","encrypted_content":"opaque"}`, false},
		{"different_id", "", good, strings.Replace(good, "c1", "c2", 1), false},
		{"different_blob", good, strings.Replace(good, "opaque", "different", 1), good, false},
		{"duplicate_terminal", "", good, good + "," + good, false},
		{"wrong_type", "", "", `{"type":"compaction","encrypted_content":123}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var r nativeCompactReceipt
			r.record(&r.added, gjson.Parse(tc.added))
			r.record(&r.done, gjson.Parse(tc.done))
			body, _, err := r.reconcile(gjson.Parse(`{"id":"r","output":[` + tc.terminal + `]}`))
			if !tc.valid {
				require.ErrorIs(t, err, errNativeCompactCheckpoint)
				return
			}
			require.NoError(t, err)
			items := gjson.GetBytes(body, "output").Array()
			require.NotEmpty(t, items)
			require.Equal(t, "opaque", items[len(items)-1].Get("encrypted_content").String())
			if tc.terminal == other {
				require.Equal(t, other, items[0].Raw)
			}
			if tc.terminal == blank {
				require.Equal(t, "keep", items[0].Get("summary").String())
				require.Equal(t, int64(42), items[0].Get("vendor").Int())
			}
		})
	}
}

func TestNativeCompactStreamBoundaries(t *testing.T) {
	const item = `{"type":"compaction","id":"c1","encrypted_content":"opaque"}`
	const start = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r\"}}\n\n"
	const added = `data: {"type":"response.output_item.added","item":` + item + `}` + "\n\n"
	const done = `data: {"type":"response.output_item.done","item":` + item + `}` + "\n\n"
	const body = `{"id":"r","status":"completed","output":[` + item + `],"extra":17}`
	const complete = `data: {"type":"response.completed","response":` + body + `}` + "\n\n"
	const bare = `data: {"type":"error","message":"temporary"}` + "\n\n"
	const failure = `data: {"type":"response.failed","response":{"status":"failed","error":{"code":"rate_limit_exceeded"},"usage":{"input_tokens":57}}}` + "\n\n"
	svc := &OpenAIGatewayService{}
	read := func(wire string) (string, error) {
		out, err := svc.readNativeCompact(context.Background(), &http.Response{Body: io.NopCloser(strings.NewReader(wire))}, time.Time{})
		return string(out), err
	}
	wire := start + added + done + complete
	got, err := read(wire + "data: [DONE]\n\n")
	require.NoError(t, err)
	require.Equal(t, wire, got)
	for _, v := range []string{body, added + complete, done + complete, complete, bare + complete} {
		got, err = read(v)
		require.NoError(t, err)
		for _, kind := range []string{"response.created", "response.output_item.added", "response.output_item.done", "response.completed"} {
			require.Equal(t, 1, strings.Count(got, "event: "+kind+"\n"), got)
		}
		require.Contains(t, got, `"extra":17`)
	}
	for _, v := range []string{bare, bare + failure, failure, `data: {"type":"response.incomplete"}` + "\n\n"} {
		got, err = read(v)
		require.NoError(t, err)
		require.Equal(t, strings.TrimSpace(v), strings.TrimSpace(got))
	}
	for _, v := range []string{done + done + complete, done + "data: [DONE]\n\n", added, `data: {"type":"response.completed","response":{"status":"completed","output":[]}}`} {
		_, err = read(v)
		require.ErrorIs(t, err, errNativeCompactCheckpoint)
	}
	got, err = read(`data: {"type":"response.completed","response":{"status":"incomplete","output":[]}}`)
	require.NoError(t, err)
	require.Contains(t, got, "response.incomplete")
	require.NotContains(t, got, "response.completed")

	got, err = read(`data: {"type":"response.completed","response":{"status":"failed","error":{"code":"rate_limit_exceeded"}}}`)
	require.NoError(t, err)
	require.Contains(t, got, "response.failed")
	require.NotContains(t, got, "response.completed")
	got, err = read(strings.Replace(complete, `"extra":17`, `"usage":{"input_tokens":7,"output_tokens":3}`, 1))
	require.NoError(t, err)
	require.Contains(t, got, `"total_tokens":10`)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = svc.readNativeCompact(ctx, &http.Response{Body: io.NopCloser(strings.NewReader(wire))}, time.Time{})
	require.ErrorIs(t, err, context.Canceled)
	_, err = svc.readNativeCompact(context.Background(), &http.Response{Body: io.NopCloser(strings.NewReader(wire))}, time.Now().Add(-time.Second))
	require.ErrorIs(t, err, errOpenAISSEFirstOutput)
	svc.cfg = &config.Config{}
	svc.cfg.Gateway.MaxLineSize = 65536
	_, err = read("data: " + strings.Repeat("x", 65537) + "\n\n" + wire)
	require.Error(t, err)
	require.NotErrorIs(t, err, errNativeCompactCheckpoint)
}

func TestNativeCompactDoesNotRetryAfterOutputOrCancellation(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
		if cancelled {
			ctx, cancel := context.WithCancel(c.Request.Context())
			cancel()
			c.Request = c.Request.WithContext(ctx)
		} else {
			_, _ = c.Writer.WriteString("already delivered")
		}
		svc := &OpenAIGatewayService{}
		retry, err := svc.checkNativeCompact(context.Background(), c, &Account{Platform: PlatformOpenAI}, &http.Response{Body: io.NopCloser(strings.NewReader("data: [DONE]\n\n"))}, false, false, time.Now(), "test", "")
		require.Error(t, err)
		require.False(t, retry)
	}
}

func TestNormalizeResponsesStreamingTerminalOutputKeepsCheckpoint(t *testing.T) {
	const checkpoint = `{"type":"compaction","id":"c","encrypted_content":"opaque"}`
	const vendor = `{"type":"other","value":"compaction"}`
	items := newResponsesStreamOutputItems()
	items.Observe([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning"}}`))
	items.Observe([]byte(`{"type":"response.output_item.done","output_index":1,"item":{"type":"message"}}`))
	terminal := []byte(`{"type":"response.completed","response":{"output":[` + checkpoint + `]}}`)
	raw, changed := normalizeResponsesStreamingTerminalOutput(terminal, nil, items, nil)
	require.False(t, changed)
	require.Equal(t, terminal, raw)
	items.Observe([]byte(`{"type":"response.output_item.done","output_index":1,"item":` + checkpoint + `}`))
	raw, changed = normalizeResponsesStreamingTerminalOutput([]byte(`{"type":"response.completed","response":{"output":[`+vendor+`]}}`), nil, items, nil)
	require.True(t, changed)
	require.Equal(t, vendor, gjson.GetBytes(raw, "response.output.0").Raw)
	require.Equal(t, checkpoint, gjson.GetBytes(raw, "response.output.1").Raw)
}

func TestNativeCompactDoesNotBypassValidationViaHTTPAcceleration(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	a, cfg := wsSSETestAccount(), newOpenAIWSV2TestConfig()
	s := &OpenAIGatewayService{cfg: cfg}
	original := NewOpenAIWSProtocolResolver(cfg).Resolve(a)
	require.Equal(t, OpenAIUpstreamTransportResponsesWebsocketV2, s.resolveOpenAIHTTPWSSSEDecision(c, a, []byte(wsSSETestRequest), original).Transport)
	MarkOpenAINativeCompactionV2(c)
	require.NotEqual(t, OpenAIUpstreamTransportResponsesWebsocketV2, s.resolveOpenAIHTTPWSSSEDecision(c, a, []byte(wsSSETestRequest), original).Transport)
}
