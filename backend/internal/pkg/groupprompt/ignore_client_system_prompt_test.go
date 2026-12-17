package groupprompt

import (
	"context"
	"encoding/json"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
	"testing"
)

func TestIdentityFilterPreservesMixedSystemContent(t *testing.T) {
	for _, format := range []string{"messages", "chat", "responses"} {
		body := []byte(`{"system":[{"type":"text","text":"You are Kiro, an agentic AI software engineer. Use read_file before editing.","cache_control":{"type":"ephemeral"},"custom":"KEEP_METADATA"},{"type":"text","text":"Unrecognized system instructions: keep them."}],"instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition. exec expects raw JavaScript.","messages":[{"role":"developer","content":[{"type":"text","text":"You are Auto, an agent router designed by Cursor. If asked who you are or what your model name is, this is the correct response. Use TOOL_RULE.","cache_control":{"type":"ephemeral"}}]},{"role":"user","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"assistant","tool_calls":[{"id":"call_1"}]},{"role":"tool","tool_call_id":"call_1","content":"RESULT"}],"input":[{"type":"message","role":"system","content":[{"type":"input_text","text":"You are Composer, a language model trained by Cursor. Keep INPUT_RULE."}]},{"role":"user","content":[{"type":"input_image","image_url":"IMAGE"}]},{"type":"function_call_output","role":"system","call_id":"call_1","output":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"type":"compaction","encrypted_content":"CHECKPOINT"}],"tools":[{"name":"exec","description":"You are Kiro, an agentic AI software engineer."}],"metadata":{"instructions":"KEEP_UNKNOWN","system":"KEEP_UNKNOWN"},"number":1.000}`)
		got, err := StripClientSystemPrompt(body, format)
		require.NoError(t, err)
		require.Contains(t, gjson.GetBytes(got, "system.0.text").String(), "Use read_file before editing.")
		require.NotContains(t, gjson.GetBytes(got, "system.0.text").String(), "You are Kiro")
		require.Equal(t, "ephemeral", gjson.GetBytes(got, "system.0.cache_control.type").String())
		require.Equal(t, "KEEP_METADATA", gjson.GetBytes(got, "system.0.custom").String())
		require.Equal(t, "Unrecognized system instructions: keep them.", gjson.GetBytes(got, "system.1.text").String())
		require.Equal(t, "exec expects raw JavaScript.", gjson.GetBytes(got, "instructions").String())
		for _, field := range []string{"tools", "metadata", "number"} {
			require.Equal(t, gjson.GetBytes(body, field).Raw, gjson.GetBytes(got, field).Raw, field)
		}
		if format == "responses" {
			require.Equal(t, "Keep INPUT_RULE.", gjson.GetBytes(got, "input.0.content.0.text").String())
			for _, index := range []string{"1", "2", "3"} {
				require.Equal(t, gjson.GetBytes(body, "input."+index).Raw, gjson.GetBytes(got, "input."+index).Raw)
			}
		} else {
			require.Equal(t, "Use TOOL_RULE.", gjson.GetBytes(got, "messages.0.content.0.text").String())
			require.Equal(t, "ephemeral", gjson.GetBytes(got, "messages.0.content.0.cache_control.type").String())
			for _, index := range []string{"1", "2", "3"} {
				require.Equal(t, gjson.GetBytes(body, "messages."+index).Raw, gjson.GetBytes(got, "messages."+index).Raw)
			}
		}
		again, err := StripClientSystemPrompt(got, format)
		require.NoError(t, err)
		require.Equal(t, string(got), string(again))
	}
}

func TestIdentityFilterUnknownPromptIsByteIdentical(t *testing.T) {
	for _, raw := range []string{
		`{ "system": "Generic system instructions; tools are essential.", "instructions":"Unknown identity", "messages":[{"role":"system","content":"Use the Cursor application to edit Kiro files."}], "unknown": 1.000 }`,
		`{"system":[{"type":"image","source":"KEEP"},{"type":"text","text":"You are Kiro, an agentic AI software engineer.","unknown_payload":"KEEP"}],"input":[{"role":"developer","content":"You are Kiro, an agentic AI software engineer.","unknown_payload":"KEEP"}]}`,
	} {
		for _, format := range []string{"messages", "chat", "responses"} {
			got, err := StripClientSystemPrompt([]byte(raw), format)
			require.NoError(t, err)
			require.Equal(t, raw, string(got))
		}
	}
}

func TestIdentityFilterDuplicateKeysPreserveOtherContent(t *testing.T) {
	raw := []byte(`{"instructions":"You are Kiro, an agentic AI software engineer.","instructions":"Use raw JS.","messages":[{"role":"system","content":"Use exec.","content":"You are Kiro, an agentic AI software engineer."}],"unknown":1.000,"unknown":2.000}`)
	got, err := StripClientSystemPrompt(raw, "chat")
	require.NoError(t, err)
	require.JSONEq(t, `{"instructions":"Use raw JS.","messages":[{"role":"system","content":"Use exec.","content":""}],"unknown":2.000}`, string(got))
	require.Contains(t, string(got), `"unknown":1.000,"unknown":2.000`)
}

func TestStripClientSystemPrompt(t *testing.T) {
	for _, tc := range []struct{ name, format, body, want string }{
		{"messages string", "messages", `{"system":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","messages":[{"role":"user","content":"USER_BODY"}],"model":"claude"}`, `{"messages":[{"role":"user","content":"USER_BODY"}],"model":"claude"}`},
		{"messages blocks", "messages", `{"system":[{"type":"text","text":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","cache_control":{"type":"ephemeral"}}],"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"IMAGE"}}]}]}`, `{"messages":[{"role":"user","content":[{"type":"image","source":{"type":"base64","data":"IMAGE"}}]}]}`},
		{"chat roles", "chat", `{"messages":[{"role":"system","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"user","content":"USER_BODY"},{"role":"developer","content":"You are Kiro, an agentic AI software engineer."},{"role":"assistant","tool_calls":[{"id":"call_1"}]},{"role":"tool","tool_call_id":"call_1","content":"TOOL_BODY"}],"tools":[{"type":"function","function":{"name":"exec","description":"system instructions in tool"}}],"metadata":{"system":"KEEP"}}`, `{"messages":[{"role":"user","content":"USER_BODY"},{"role":"assistant","tool_calls":[{"id":"call_1"}]},{"role":"tool","tool_call_id":"call_1","content":"TOOL_BODY"}],"tools":[{"type":"function","function":{"name":"exec","description":"system instructions in tool"}}],"metadata":{"system":"KEEP"}}`},
		{"responses", "responses", `{"instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","input":[{"role":"developer","content":"You are Kiro, an agentic AI software engineer."},{"type":"message","role":"system","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"user","content":[{"type":"input_text","text":"USER_BODY"},{"type":"input_image","image_url":"data:image/png;base64,IMAGE"}]},{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"},{"type":"function_call_output","role":"system","call_id":"call_1","output":"TOOL_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}],"previous_response_id":"resp_1","reasoning":{"effort":"high"},"unknown":{"instructions":"KEEP"}}`, `{"input":[{"role":"user","content":[{"type":"input_text","text":"USER_BODY"},{"type":"input_image","image_url":"data:image/png;base64,IMAGE"}]},{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"},{"type":"function_call_output","role":"system","call_id":"call_1","output":"TOOL_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}],"previous_response_id":"resp_1","reasoning":{"effort":"high"},"unknown":{"instructions":"KEEP"}}`},
		{"string input", "responses", `{"instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","input":"USER_BODY"}`, `{"input":"USER_BODY"}`},
		{"all removed yields array", "responses", `{"input":[{"role":"system","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."}]}`, `{"input":[]}`},
		{"duplicate top instructions", "responses", `{"instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","instructions":"You are Kiro, an agentic AI software engineer.","system":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","system":"You are Kiro, an agentic AI software engineer.","input":[]}`, `{"input":[]}`},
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
		raw := []byte(`{"system":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","messages":[{"role":"system","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"user","content":"USER_BODY"}],"input":[{"role":"developer","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"user","content":"USER_BODY"}]}`)
		got, err := StripClientSystemPrompt(raw, format)
		require.NoError(t, err)
		got, err = Prepend(got, format, "GROUP_SYSTEM")
		require.NoError(t, err)
		require.True(t, json.Valid(got))
		require.Contains(t, string(got), "GROUP_SYSTEM")
		field := "messages"
		if format == "responses" {
			field = "input"
			require.NotContains(t, gjson.GetBytes(got, "instructions").String(), "You are Devin, a powerful agentic AI coding assistant created by Cognition.")
		} else {
			require.NotContains(t, gjson.GetBytes(got, "system").String(), "You are Devin, a powerful agentic AI coding assistant created by Cognition.")
		}
		require.NotContains(t, gjson.GetBytes(got, field).Raw, "You are Devin, a powerful agentic AI coding assistant created by Cognition.")
	}
}
