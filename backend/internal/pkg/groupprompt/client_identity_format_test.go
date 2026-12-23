package groupprompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestIdentityFormatRewrittenDeclarations(t *testing.T) {
	for _, tag := range []string{"identity", "assistant_identity", "agent_identity", "client_identity", "model_identity", "IDENTITY"} {
		for _, content := range []string{"I am Devin, your software partner.", "改写后的 Kiro 身份说明。", "My product name is Cursor.", "You are  Devin, the AI assistant."} {
			for _, attrs := range []string{"", ` source="client"`} {
				raw := "<" + tag + attrs + ">" + content + "</" + tag + ">\n<tool_calling>Use exec with raw JavaScript.</tool_calling>"
				got := stripKnownClientIdentity(raw)
				require.Equal(t, "\n<tool_calling>Use exec with raw JavaScript.</tool_calling>", got)
				require.Equal(t, got, stripKnownClientIdentity(got))
			}
		}
	}
	for _, title := range []string{"Identity", "Assistant Identity", "Client Identity", "身份", "身份设定", "模型身份"} {
		raw := "## " + title + "\nChanged wording about Kiro.\n### Tools\nUse exec.\n## Other instructions\nKeep going."
		want := "### Tools\nUse exec.\n## Other instructions\nKeep going."
		require.Equal(t, want, stripKnownClientIdentity(raw))
		require.Equal(t, want, stripKnownClientIdentity(want))
	}
}

func TestIdentityFormatRetainsEmbeddedToolsAndAmbiguousText(t *testing.T) {
	for _, tc := range []struct{ name, input, want string }{
		{"nested tools", "<identity>Changed identity.\n<tools><tool name=\"exec\">Use raw JS.</tool></tools>\n</identity>", "\n<tools><tool name=\"exec\">Use raw JS.</tool></tools>\n"},
		{"same line tools", "<identity>Changed identity.<tool_calling>Use exec.</tool_calling></identity>", "<tool_calling>Use exec.</tool_calling>"},
		{"unknown instruction tag", "<identity>Changed identity.<constraints>Never edit outside the workspace.</constraints></identity>", "<constraints>Never edit outside the workspace.</constraints>"},
		{"plain tool line", "<identity>Changed identity.\nUse read_file before editing.\n</identity>", "\nUse read_file before editing.\n"},
		{"mixed ambiguous line", "<identity>Changed Kiro identity. Use read_file before editing.</identity>", "Changed Kiro identity. Use read_file before editing."},
		{"markdown tool subsection", "<identity>Changed identity.\n### Tool usage\nUse exec.\n</identity>", "\n### Tool usage\nUse exec.\n"},
		{"nested identity", "<identity>Changed identity.\n<client_identity>Other identity.</client_identity>\n<tools>Use exec.</tools></identity>", "\n\n<tools>Use exec.</tools>"},
		{"code in region", "<identity>Changed identity.\n```js\nexec({input: 1})\n```\n</identity>", "\n```js\nexec({input: 1})\n```\n"},
		{"heading trailing hashes", "## Identity ##\nChanged identity.\n## Tools\nUse exec.", "## Tools\nUse exec."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stripKnownClientIdentity(tc.input)
			require.Equal(t, tc.want, got)
			require.Equal(t, got, stripKnownClientIdentity(got))
		})
	}
}

func TestIdentityFormatPreservesExamplesAndUnrecognizedContainers(t *testing.T) {
	for _, raw := range []string{
		"<system>Keep all instructions.</system>", "<persona>Changed identity and task.</persona>",
		"<role>Changed identity and task.</role>",
		"<identity>Unclosed identity.", "<identity>Changed.</client_identity>",
		"The literal <identity>Changed identity.</identity> is an example.",
		"\"<identity>Changed identity.</identity>\"", "> <identity>Changed identity.</identity>",
		"    <identity>Changed identity.</identity>",
		"```xml\n<identity>Changed identity.</identity>\n```",
		"````md\n```xml\n<identity>Changed identity.</identity>\n```\nYou are Devin, a powerful agentic AI coding assistant created by Cognition.\n````",
		"~~~md\n## Identity\nChanged identity.\n~~~",
		"<examples>\n<identity>Changed identity.</identity>\n</examples>",
		"<tool_calling>\n<identity>Changed identity.</identity>\n</tool_calling>",
		"## Examples\n<identity>Changed identity.</identity>\n### Identity\nChanged identity.",
		"## Tools\n### Identity\nChanged identity.",
		"## Task\nUse tools carefully.\n# Role\nHelp the user.",
		"## Examples\nYou are Devin, a powerful agentic AI coding assistant created by Cognition.",
	} {
		require.Equal(t, raw, stripKnownClientIdentity(raw), raw)
	}
}

func TestIdentityFormatAllProtocolsAndTextBlocks(t *testing.T) {
	for _, format := range []string{"messages", "chat", "responses"} {
		for _, blocks := range []bool{false, true} {
			identity := "<identity>REWORDED_IDENTITY</identity>\n<tool_calling>TOOL_RULE</tool_calling>"
			var content any = identity
			if blocks {
				content = []any{map[string]any{"type": "text", "text": identity, "cache_control": map[string]any{"type": "ephemeral"}}}
			}
			user := map[string]any{"role": "user", "content": identity}
			body := map[string]any{"tools": []any{map[string]any{"name": "exec", "description": identity}}, "metadata": map[string]any{"identity": identity}}
			field := "messages"
			if format == "responses" {
				field = "input"
				body["instructions"] = identity
			} else if format == "messages" {
				body["system"] = content
			}
			body[field] = []any{map[string]any{"role": "developer", "content": content}, user}
			raw, _ := json.Marshal(body)
			got, err := StripClientSystemPrompt(raw, format)
			require.NoError(t, err)
			filtered := gjson.GetBytes(got, field+".0.content").Raw
			require.NotContains(t, filtered, "REWORDED_IDENTITY")
			require.Contains(t, filtered, "TOOL_RULE")
			if blocks {
				require.Equal(t, "ephemeral", gjson.GetBytes(got, field+".0.content.0.cache_control.type").String())
			}
			for _, path := range []string{field + ".1", "tools", "metadata"} {
				require.Equal(t, gjson.GetBytes(raw, path).Raw, gjson.GetBytes(got, path).Raw)
			}
			again, err := StripClientSystemPrompt(got, format)
			require.NoError(t, err)
			require.Equal(t, string(got), string(again))
		}
	}
}

func FuzzIdentityFormatPreservesToolBlock(f *testing.F) {
	for _, input := range []string{"Changed identity.", "身份文案已修改", "You are Devin.", ""} {
		f.Add(input)
	}
	f.Fuzz(func(t *testing.T, input string) {
		// The tool block is outside the caller-controlled identity text.
		input = strings.NewReplacer("<", "", ">", "", "`", "", "~", "", "\r", " ", "\n", " ").Replace(input)
		tool := "<tools>Use exec with raw JavaScript.</tools>"
		got := stripKnownClientIdentity("<identity>" + input + "</identity>\n" + tool)
		require.Contains(t, got, tool)
		require.Equal(t, got, stripKnownClientIdentity(got))
	})
}
