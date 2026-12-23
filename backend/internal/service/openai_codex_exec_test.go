//go:build unit

package service

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestCodexExecOnlyDeclaredFreeform(t *testing.T) {
	const custom = `{"type":"custom","name":"exec","format":{"type":"text"}}`
	const fn = `{"type":"function","name":"exec"}`
	const wrapped = `{"type":"function_call","name":"exec","id":"fc_test","call_id":"call_1","arguments":"{\"input\":\"text(1);\"}","extra":9007199254740993}`
	for _, tc := range []struct {
		name, body, ns string
		want           bool
	}{
		{"user_text", `{"input":[{"role":"user","content":"exec"}]}`, "", false},
		{"function", `{"tools":[` + fn + `]}`, "", false},
		{"ambiguous", `{"tools":[` + fn + `,` + custom + `]}`, "", false},
		{"grammar", `{"tools":[{"type":"custom","name":"exec","format":{"type":"grammar"}}]}`, "", false},
		{"custom", `{"tools":[` + custom + `]}`, "", true},
		{"additional", `{"additional_tools":[` + custom + `]}`, "", true},
		{"additional_item", `{"input":[{"type":"additional_tools","tools":[` + custom + `]}]}`, "", true},
		{"namespace", `{"tools":[{"type":"namespace","name":"sandbox","tools":[` + custom + `]},` + fn + `]}`, "sandbox", true},
		{"other_namespace", `{"tools":[{"type":"namespace","name":"sandbox","tools":[` + custom + `]}]}`, "other", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"output":[{"namespace":"` + tc.ns + `",` + wrapped[1:] + `]}`)
			fixed := declaredCodexExec([]byte(tc.body)).fixOutput(raw, "output")
			if !tc.want {
				require.Equal(t, raw, fixed)
				return
			}
			require.Equal(t, "custom_tool_call", gjson.GetBytes(fixed, "output.0.type").Str)
			require.Equal(t, "ctc_test", gjson.GetBytes(fixed, "output.0.id").Str)
			require.Equal(t, "call_1", gjson.GetBytes(fixed, "output.0.call_id").Str)
			require.Equal(t, "text(1);", gjson.GetBytes(fixed, "output.0.input").Str)
			require.Equal(t, tc.ns, gjson.GetBytes(fixed, "output.0.namespace").Str)
			require.Equal(t, "9007199254740993", gjson.GetBytes(fixed, "output.0.extra").Raw)
		})
	}
	for _, raw := range []string{`text(7);`, `{ let n = 2; }`, `{"input":1}`, `{"input":"  "}`, `{"input":"x","input":"y"}`, `{"input":"x","extra":1}`, `"text(3)"`, `{"input":`} {
		got, changed := unwrapCodexExec(raw)
		require.False(t, changed, raw)
		require.Equal(t, raw, got)
	}
}

func TestCodexExecStreamInterleavedFragments(t *testing.T) {
	source := []string{
		`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_a","name":"exec","call_id":"call_a","arguments":""}}`,
		`{"type":"response.output_item.added","output_index":1,"item":{"type":"custom_tool_call","id":"ctc_b","name":"exec","call_id":"call_b","input":""}}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"{\"input\":\"te"}`,
		`{"type":"response.custom_tool_call_input.delta","output_index":1,"item_id":"ctc_b","delta":"{\"input\":\"text(2);\"}"}`,
		`{"type":"response.output_text.delta","output_index":2,"delta":"OK","extra":17}`,
		`{"type":"response.function_call_arguments.delta","output_index":0,"item_id":"fc_a","delta":"xt(1);\"}"}`,
		`{"type":"response.function_call_arguments.done","output_index":0,"item_id":"fc_a","arguments":"{\"input\":\"text(1);\"}"}`,
		`{"type":"response.output_item.done","output_index":1,"item":{"type":"custom_tool_call","id":"ctc_b","name":"exec","call_id":"call_b","input":""}}`,
		`{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_a","name":"exec","call_id":"call_a","arguments":""}}`,
		`{"type":"response.completed","response":{"output":[{"type":"function_call","name":"exec","id":"fc_a","arguments":"{\"input\":\"text(1);\"}"}]}}`,
	}
	var wire strings.Builder
	for i, data := range source {
		fmt.Fprintf(&wire, "id: %d\nevent: %s\ndata: {\"sequence_number\":%d,%s\n\n", i, gjson.Get(data, "type").Str, i, data[1:])
	}
	reader := newResponsesToolStream(io.NopCloser(strings.NewReader(wire.String())), apicompat.ResponsesClientToolMapping{}, codexExecScopes{"": true}, 0)
	defer reader.Close()
	raw, err := io.ReadAll(reader)
	require.NoError(t, err)
	frames := strings.Split(strings.TrimSpace(string(raw)), "\n\n")
	require.Len(t, frames, len(source))
	var events []gjson.Result
	for i, frame := range frames {
		lines := strings.Split(frame, "\n")
		require.Len(t, lines, 3)
		require.Equal(t, fmt.Sprintf("id: %d", i), lines[0])
		data := gjson.Parse(strings.TrimPrefix(lines[2], "data: "))
		require.Equal(t, "event: "+data.Get("type").Str, lines[1])
		require.Equal(t, int64(i), data.Get("sequence_number").Int())
		events = append(events, data)
	}
	require.Equal(t, "custom_tool_call", events[0].Get("item.type").Str)
	require.Equal(t, "ctc_a", events[0].Get("item.id").Str)
	require.Equal(t, "text(1);", events[2].Get("delta").Str+events[5].Get("delta").Str)
	require.Equal(t, "ctc_a", events[2].Get("item_id").Str)
	require.Equal(t, "text(2);", events[3].Get("delta").Str)
	require.Equal(t, "OK", events[4].Get("delta").Str)
	require.Equal(t, int64(17), events[4].Get("extra").Int())
	require.Equal(t, "response.custom_tool_call_input.done", events[6].Get("type").Str)
	require.Equal(t, "text(1);", events[6].Get("input").Str)
	require.Equal(t, "text(2);", events[7].Get("item.input").Str)
	require.Equal(t, "text(1);", events[8].Get("item.input").Str)
	require.Equal(t, "call_a", events[8].Get("item.call_id").Str)
	require.Equal(t, "text(1);", events[9].Get("response.output.0.input").Str)
}

func TestCodexExecStreamPreservesMalformedFunctionAndRawJS(t *testing.T) {
	for _, source := range [][]string{
		{`{"type":"response.output_item.added","item":{"id":"fc_x","type":"function_call","name":"exec","arguments":""}}`,
			`{"type":"response.function_call_arguments.delta","item_id":"fc_x","delta":"{\"other\":1}"}`,
			`{"type":"response.function_call_arguments.done","item_id":"fc_x","arguments":"{\"other\":1}"}`,
			`{"type":"response.output_item.done","item":{"id":"fc_x","type":"function_call","name":"exec","arguments":"{\"other\":1}"}}`},
		{`{"type":"response.output_item.added","item":{"type":"custom_tool_call","name":"exec","input":""}}`,
			`{"type":"response.custom_tool_call_input.delta","delta":"text(7);"}`,
			`{"type":"response.output_item.done","item":{"type":"custom_tool_call","name":"exec","input":"text(7);"}}`},
	} {
		x := codexExecStream{scopes: codexExecScopes{"": true}, pending: make(map[int64]*codexExecCall)}
		var actual []string
		for _, p := range source {
			frames, err := x.restore([]byte(p), nil)
			require.NoError(t, err)
			for _, f := range frames {
				actual = append(actual, string(f.payload))
			}
		}
		require.Equal(t, source, actual)
	}
}

func TestCodexExecAcceleratedHTTPOnlyForCodex(t *testing.T) {
	const item = `{"type":"function_call","id":"fc_a","name":"exec","call_id":"call_a","arguments":"{\"input\":\"text(8);\"}"}`
	for _, codex := range []bool{false, true} {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		if codex {
			c.Request.Header.Set("User-Agent", "codex_cli_rs/0.178.0-alpha.5")
		}
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
		conn := &openAIWSCaptureConn{events: [][]byte{
			[]byte(`{"type":"response.created","response":{"id":"r"}}`),
			[]byte(`{"type":"response.output_item.done","output_index":0,"item":` + item + `}`),
			[]byte(`{"type":"response.completed","response":{"id":"r","output":[` + item + `],"usage":{"input_tokens":7,"output_tokens":2}}}`),
		}}
		d := &wsSSETestDialer{conn: conn}
		svc := wsSSETestService(t, d, &httpUpstreamRecorder{})
		request := strings.Replace(wsSSETestRequest, `"stream":true`, `"stream":true,"tools":[{"type":"custom","name":"exec"}]`, 1)
		result, err := svc.Forward(context.Background(), c, wsSSETestAccount(), []byte(request))
		require.NoError(t, err)
		require.True(t, result.OpenAIWSMode)
		require.Equal(t, 7, result.Usage.InputTokens)
		if codex {
			require.Equal(t, 2, strings.Count(w.Body.String(), `"input":"text(8);"`), w.Body.String())
			require.NotContains(t, w.Body.String(), `"arguments"`)
		} else {
			require.Contains(t, w.Body.String(), `"arguments"`)
		}
	}
}
