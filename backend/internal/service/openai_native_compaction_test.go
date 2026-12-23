//go:build unit

package service

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

// A compaction item follows the same terminal reconstruction rules as other
// output items. A nonempty terminal wins ties; a short terminal is rebuilt.
func TestNativeCompactStreamingTerminalOutput(t *testing.T) {
	const checkpoint = `{"type":"compaction","id":"c","encrypted_content":"opaque"}`
	const msg = `{"type":"message","role":"assistant","content":"summary"}`
	for _, tc := range []struct {
		name           string
		done           []string
		terminal, want string
		changed        bool
	}{
		{"equal_length", []string{checkpoint}, msg, msg, false},
		{"shorter_terminal", []string{msg, checkpoint}, checkpoint, msg + "," + checkpoint, true},
		{"empty_terminal", []string{checkpoint}, "", checkpoint, true},
		{"terminal_only", nil, checkpoint, checkpoint, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			items := newResponsesStreamOutputItems()
			for i, item := range tc.done {
				items.Observe([]byte(fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":%s}`, i, item)))
			}
			terminal := []byte(`{"type":"response.completed","response":{"output":[` + tc.terminal + `]}}`)
			got, changed := normalizeResponsesStreamingTerminalOutput(terminal, nil, items, nil)
			require.Equal(t, tc.changed, changed)
			require.JSONEq(t, "["+tc.want+"]", gjson.GetBytes(got, "response.output").Raw)
		})
	}
}

func TestNativeCompactUsesNormalHTTPAccelerationDecision(t *testing.T) {
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	a, cfg := wsSSETestAccount(), newOpenAIWSV2TestConfig()
	s := &OpenAIGatewayService{cfg: cfg}
	original := NewOpenAIWSProtocolResolver(cfg).Resolve(a)
	require.Equal(t, OpenAIUpstreamTransportResponsesWebsocketV2, s.resolveOpenAIHTTPWSSSEDecision(c, a, []byte(wsSSETestRequest), original).Transport)
	MarkOpenAINativeCompactionV2(c)
	require.Equal(t, OpenAIUpstreamTransportResponsesWebsocketV2, s.resolveOpenAIHTTPWSSSEDecision(c, a, []byte(wsSSETestRequest), original).Transport)
}
