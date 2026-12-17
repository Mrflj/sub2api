package groupprompt

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestStripClientSystemPrompt(t *testing.T) {
	for _, tc := range []struct{ name, format, body, want string }{
		{"messages string", "messages", `{"system":"CLIENT_SYSTEM","messages":[{"role":"user","content":"USER_BODY"}],"model":"claude"}`, `{"messages":[{"role":"user","content":"USER_BODY"}],"model":"claude"}`},
		{"messages blocks", "messages", `{"system":[{"type":"text","text":"CLIENT_SYSTEM","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"IMAGE"}}]}]}`, `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"IMAGE"}}]}]}`},
		{"chat roles", "chat", `{"messages":[{"role":"system","content":"CLIENT_SYSTEM"},{"role":"user","content":"USER_BODY"},{"role":"developer","content":"CLIENT_DEV"},{"role":"assistant","tool_calls":[{"id":"call_1"}]},{"role":"tool","tool_call_id":"call_1","content":"TOOL_BODY"}],"tools":[{"type":"function","function":{"name":"exec","description":"system instructions in tool"}}],"metadata":{"system":"KEEP"}}`, `{"messages":[{"role":"user","content":"USER_BODY"},{"role":"assistant","tool_calls":[{"id":"call_1"}]},{"role":"tool","tool_call_id":"call_1","content":"TOOL_BODY"}],"tools":[{"type":"function","function":{"name":"exec","description":"system instructions in tool"}}],"metadata":{"system":"KEEP"}}`},
		{"responses", "responses", `{"instructions":"CLIENT_SYSTEM","input":[{"role":"developer","content":"CLIENT_DEV"},{"type":"message","role":"system","content":"CLIENT_SYSTEM"},{"role":"user","content":[{"type":"input_text","text":"USER_BODY"},{"type":"input_image","image_url":"data:image/png;base64,IMAGE"}]},{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"},{"type":"function_call_output","role":"system","call_id":"call_1","output":"TOOL_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}],"previous_response_id":"resp_1","reasoning":{"effort":"high"},"unknown":{"instructions":"KEEP"}}`, `{"input":[{"role":"user","content":[{"type":"input_text","text":"USER_BODY"},{"type":"input_image","image_url":"data:image/png;base64,IMAGE"}]},{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"},{"type":"function_call_output","role":"system","call_id":"call_1","output":"TOOL_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}],"previous_response_id":"resp_1","reasoning":{"effort":"high"},"unknown":{"instructions":"KEEP"}}`},
		{"string input", "responses", `{"instructions":"CLIENT_SYSTEM","input":"USER_BODY"}`, `{"input":"USER_BODY"}`},
		{"all removed yields array", "responses", `{"input":[{"role":"system","content":"CLIENT_SYSTEM"}]}`, `{"input":[]}`},
		{"duplicate top instructions", "responses", `{"instructions":"CLIENT_SYSTEM","instructions":"CLIENT_DEV","system":"CLIENT_SYSTEM","system":"CLIENT_DEV","input":[]}`, `{"input":[]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := []byte(tc.body)
			got, err := StripClientSystemPrompt(original, tc.format)
			require.NoError(t, err)
			require.JSONEq(t, tc.want, string(got))
			require.Equal(t, tc.body, string(original), "caller buffer must remain unchanged")
			again, err := StripClientSystemPrompt(got, tc.format)
			require.NoError(t, err)
			require.Equal(t, string(got), string(again), "idempotent")
		})
	}
}

func TestStripClientSystemPromptNoopAndInvalid(t *testing.T) {
	for _, format := range []string{"chat", "messages", "responses"} {
		raw := []byte("{ \"model\": \"m\", \"input\": [], \"messages\": [{\"role\":\"user\",\"content\":\"system instructions in USER_BODY\"}], \"unknown\": 1.000 }")
		got, err := StripClientSystemPrompt(raw, format)
		require.NoError(t, err)
		require.Equal(t, raw, got)
		for _, invalid := range []string{"null", "[]", `{"input":`, "true", ""} {
			_, err = StripClientSystemPrompt([]byte(invalid), format)
			require.Error(t, err)
		}
	}
	raw := []byte("not JSON")
	got, err := StripClientSystemPrompt(raw, "gemini")
	require.NoError(t, err)
	require.Equal(t, raw, got)
	ctx := WithIgnoreClientSystemPrompt(context.Background(), true)
	require.True(t, IgnoreClientSystemPromptFromContext(ctx))
	require.False(t, IgnoreClientSystemPromptFromContext(context.Background()))
	require.False(t, IgnoreClientSystemPromptFromContext(nil))
}

func TestStripThenPrependRetainsServerPrompt(t *testing.T) {
	for _, format := range []string{"messages", "chat", "responses"} {
		raw := []byte(`{"system":"CLIENT_SYSTEM","instructions":"CLIENT_SYSTEM","messages":[{"role":"system","content":"CLIENT_SYSTEM"},{"role":"user","content":"USER_BODY"}],"input":[{"role":"developer","content":"CLIENT_SYSTEM"},{"role":"user","content":"USER_BODY"}]}`)
		got, err := StripClientSystemPrompt(raw, format)
		require.NoError(t, err)
		got, err = Prepend(got, format, "GROUP_SYSTEM")
		require.NoError(t, err)
		require.True(t, json.Valid(got))
		require.Contains(t, string(got), "GROUP_SYSTEM")
		field := "messages"
		if format == "responses" {
			field = "input"
			require.NotContains(t, gjson.GetBytes(got, "instructions").String(), "CLIENT_SYSTEM")
		} else {
			require.NotContains(t, gjson.GetBytes(got, "system").String(), "CLIENT_SYSTEM")
		}
		require.NotContains(t, gjson.GetBytes(got, field).Raw, "CLIENT_SYSTEM")
	}
}
