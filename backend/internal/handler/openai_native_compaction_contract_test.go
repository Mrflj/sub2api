//go:build unit

package handler

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type nativeCompactFixture struct {
	service.HTTPUpstream
	replies []string
	ids     []int64
	bodies  [][]byte
}

func (u *nativeCompactFixture) Do(req *http.Request, _ string, id int64, _ int) (*http.Response, error) {
	b, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	u.ids = append(u.ids, id)
	u.bodies = append(u.bodies, b)
	i := min(len(u.ids), len(u.replies)) - 1
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(u.replies[i]))}, nil
}

func TestNativeCompactionContractHTTP(t *testing.T) {
	const cmp = `{"type":"compaction","id":"cmp_fixture","encrypted_content":"opaque-fixture"}`
	const msg = `{"type":"message","id":"msg_echo","role":"assistant","content":[{"type":"output_text","text":"OK"}]}`
	const user = `{"type":"message","role":"user","content":"track fixture-724"}`
	const rs = `{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"r-fixture"}`
	const raw = `const r = 7; text(r);`
	const wrapped = `{"input":"const r = 7; text(r);"}`
	const agent = `{"type":"function_call_output","namespace":"agent","name":"ide_context","output":"file fixture.go"}`
	const trigger = `{"type":"compaction_trigger"}`
	const tools = `[{"type":"custom","name":"exec","description":"Accepts raw JavaScript source text, not JSON, quoted strings, or markdown code fences.","format":{"type":"text"}}]`
	tool := func(payload string) string {
		b, _ := json.Marshal(payload)
		return `{"type":"custom_tool_call","name":"exec","id":"ctc_1","call_id":"call_1","input":` + string(b) + `}`
	}
	evt := func(index int, item string) string {
		return fmt.Sprintf("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":%d,\"item\":%s}\n\n", index, item)
	}
	terminal := func(output string) string {
		return "event: response.completed\ndata: " + `{"type":"response.completed","response":{"id":"resp_probe","object":"response","status":"completed","output":[` + output + `],"usage":{"input_tokens":244632,"output_tokens":1484,"output_tokens_details":{"reasoning_tokens":1479},"total_tokens":246116}}}` + "\n\n"
	}

	const function = `{"type":"function_call","name":"exec","id":"fc_1","call_id":"call_1","arguments":"{\"input\":\"const r = 7; text(r);\"}"}`
	valid := evt(0, cmp) + terminal(cmp)
	ok := evt(0, msg) + terminal(msg)
	compact := user + "," + agent + "," + trigger
	for _, accountType := range []string{service.AccountTypeOAuth, service.AccountTypeAPIKey} {
		for _, pass := range []bool{false, true} {
			for _, tc := range []struct {
				name, in string
				replies  []string
				want     string
			}{
				{"valid", compact, []string{valid}, "compact"},
				{"one_retry", compact, []string{ok, valid}, "compact"},
				{"persistent_invalid", compact, []string{ok, ok}, "error"},
				{"done_only", compact, []string{evt(0, cmp) + terminal(msg)}, "compact"},
				{"terminal_only", compact, []string{evt(0, rs) + evt(1, msg) + terminal(cmp)}, "compact"},
				{"ordinary_ok", cmp + "," + user, []string{ok}, "ordinary"},
				{"wrapped_exec", cmp + "," + user, []string{evt(0, tool(wrapped)) + terminal(tool(wrapped))}, "exec"},
				{"function_exec", cmp + "," + user, []string{evt(0, function) + terminal(function)}, "exec"},
			} {
				t.Run(fmt.Sprintf("%s/passthrough=%t/%s", accountType, pass, tc.name), func(t *testing.T) {
					u := &nativeCompactFixture{replies: tc.replies}
					h := newOpenAIResponsesFailoverTestHandler(t, u, service.Account{ID: 1, Platform: service.PlatformOpenAI, Type: accountType, Status: service.StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "synthetic", "access_token": "synthetic"}, Extra: map[string]any{"openai_passthrough": pass, "openai_responses_supported": true}})
					model := "gpt-6.2-sol"
					b := `{"model":"` + model + `","store":false,"stream":true,"instructions":"finish the task","reasoning":{"effort":"high"},"tools":` + tools + `,"input":[` + tc.in + `]}`
					w := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(w)
					c.Request = httptest.NewRequest("POST", "/v1/responses", strings.NewReader(b))
					c.Request.Header.Set("Content-Type", "application/json")
					c.Request.Header.Set("User-Agent", "codex_cli_rs/0.178.0-alpha.5")
					c.Request.Header.Set("Originator", "codex_cli_rs")
					gid := int64(3132)
					c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{ID: 99, AllowLongContext: true, GroupID: &gid, Group: &service.Group{ID: gid, Platform: service.PlatformOpenAI}, User: &service.User{ID: 100}})
					c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 100})
					h.Responses(c)

					require.Len(t, u.ids, len(tc.replies), w.Body.String())
					for i, id := range u.ids {
						require.Equal(t, int64(1), id)
						require.JSONEq(t, string(u.bodies[0]), string(u.bodies[i]))
					}
					if tc.want == "error" {
						require.Equal(t, http.StatusBadGateway, w.Code, w.Body.String())
						require.NotContains(t, w.Body.String(), "response.completed")
						require.Contains(t, w.Body.String(), "compaction")
						return
					}
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
					var final, done gjson.Result
					checkpoints := 0
					for _, line := range strings.Split(w.Body.String(), "\n") {
						data, found := strings.CutPrefix(line, "data: ")
						if !found {
							continue
						}
						switch gjson.Get(data, "type").String() {
						case "response.output_item.done":
							done = gjson.Get(data, "item")
							if done.Get("type").String() == "compaction" {
								checkpoints++
								require.Equal(t, "opaque-fixture", done.Get("encrypted_content").String())
							}
						case "response.completed":
							final = gjson.Get(data, "response")
						}
					}
					require.Equal(t, int64(1484), final.Get("usage.output_tokens").Int(), w.Body.String())
					switch tc.want {
					case "compact":
						require.Equal(t, 1, checkpoints)
						require.Equal(t, "opaque-fixture", final.Get(`output.#(type=="compaction").encrypted_content`).String())
						if tc.name == "one_retry" {
							require.NotContains(t, w.Body.String(), "msg_echo")
						}
					case "ordinary":
						require.Equal(t, "OK", final.Get("output.0.content.0.text").String())
					case "exec":
						for _, call := range []gjson.Result{done, final.Get("output.0")} {
							require.Equal(t, "custom_tool_call", call.Get("type").String())
							require.Equal(t, raw, call.Get("input").String())
							require.Equal(t, "call_1", call.Get("call_id").String())
						}
					}
				})
			}
		}
	}
}
