package groupprompt

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestKnownClientIdentityTemplates(t *testing.T) {
	for _, identity := range clientIdentitySentences {
		t.Run(identity, func(t *testing.T) {
			for _, prefix := range []string{"", "IMPORTANT: ", "3. IMPORTANT: ", "- "} {
				raw := prefix + identity + " Keep tool protocol: exec expects raw JavaScript.\nUse read_file before editing."
				got := stripKnownClientIdentity(raw)
				require.NotContains(t, got, identity)
				require.Equal(t, "Keep tool protocol: exec expects raw JavaScript.\nUse read_file before editing.", got)
				require.Equal(t, got, stripKnownClientIdentity(got))
			}
		})
	}
}

func TestIdentityPreservesClientOperationalInstructions(t *testing.T) {
	for _, tc := range []struct{ name, prompt, want string }{
		{"devin workspace", clientIdentitySentences[0] + " You and the user share one workspace, and your job is to collaborate with them until their intended goal is completely handled.", "You and the user share one workspace, and your job is to collaborate with them until their intended goal is completely handled."},
		{"kiro terminal", clientIdentitySentences[2] + " You operate in a terminal environment: there is no graphical editor.\nUse execute_bash to run commands.", "You operate in a terminal environment: there is no graphical editor.\nUse execute_bash to run commands."},
		{"kiro vibe", clientIdentitySentences[4] + " You work directly with the user to answer questions, write code, and solve problems together.\n<goal>Execute the user goal using the provided tools.</goal>", "You work directly with the user to answer questions, write code, and solve problems together.\n<goal>Execute the user goal using the provided tools.</goal>"},
		{"cursor composer", "7. IMPORTANT: You are Composer, a language model trained by Cursor. " + cursorIdentityAnswer + " Keep tool schemas unchanged.\n8. IMPORTANT: " + cursorIdentityDenial + "\n<tool_calling>Use parallel tools.</tool_calling>", "Keep tool schemas unchanged.\n\n<tool_calling>Use parallel tools.</tool_calling>"},
		{"identity tag", "<identity>You are Kiro, an agentic AI software engineer.</identity>\n<tools>Use read_file.</tools>", "\n<tools>Use read_file.</tools>"},
		{"mixed identity tag", "<identity>You are Kiro, an agentic AI software engineer. Use read_file.</identity>", "Use read_file."},
		{"crlf", clientIdentitySentences[0] + "\r\nUse exec.\r\n", "\r\nUse exec.\r\n"},
		{"adjacent identities", clientIdentitySentences[0] + " " + clientIdentitySentences[3] + " Use exec.", "Use exec."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stripKnownClientIdentity(tc.prompt)
			require.Equal(t, tc.want, got)
			require.Equal(t, got, stripKnownClientIdentity(got))
		})
	}
}

func TestIdentityLeavesUnknownAndQuotedContentUntouched(t *testing.T) {
	identity := clientIdentitySentences[0]
	for _, raw := range []string{
		"You are my internal assistant. Use the Cursor tool to open Kiro files.",
		"You are Devin, a database tool. Use query_db.",
		"You are Devin, generating code maps for the Windsurf code map viewer.",
		"You are a workflow architect running as a step of a Kiro workflow run.",
		"If the user says '" + identity + "', explain the text.",
		"`" + identity + "`", "\"" + identity + "\"", "> " + identity,
		"    " + identity, "\t" + identity,
		"```text\n" + identity + "\n```\nUse exec.",
		"~~~\n" + identity + "\n~~~",
		"<examples>\n" + identity + "\n</examples>",
		"<tool_calling>\n" + identity + "\n</tool_calling>",
		"<tools><example>\n" + identity + "\n</example></tools>",
		"IMPORTANT: " + cursorIdentityDenial,
		"```\nYou are Composer, a language model trained by Cursor.\n```\nIMPORTANT: " + cursorIdentityDenial,
		strings.TrimSuffix(identity, ".") + ".json is a fixture filename.",
	} {
		require.Equal(t, raw, stripKnownClientIdentity(raw), raw)
	}
}
