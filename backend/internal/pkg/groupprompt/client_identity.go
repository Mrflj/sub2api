package groupprompt

import (
	"regexp"
	"strings"
)

// These sentences come from local Devin 3.17.21, Cursor 3.34.23 and
// Kiro 1.7.43 packages. Match complete declarations rather than brand keywords.
// Environment, task, tool and collaboration instructions are deliberately absent.
var clientIdentitySentences = []string{
	"You are Devin, a powerful agentic AI coding assistant created by Cognition.",
	"You are Cascade, a powerful agentic AI coding assistant designed by the Codeium engineering team: a world-class AI company based in Silicon Valley, California.",
	"You are Kiro CLI, an agentic AI software engineer that runs in the command line.",
	"You are Kiro, an agentic AI software engineer working inside the Kiro IDE, an AI-powered development environment built on VS Code.",
	"You are Kiro, an AI software engineer operating in Vibe mode.",
	"You are Kiro, an agentic AI software engineer.",
	"You are an AI coding assistant, powered by Composer.",
	"You are a powerful agentic AI coding assistant powered by Cursor.",
	"You are Composer, a language model trained by Cursor.",
	"You are Auto, an agent router designed by Cursor.",
	"You are Cursor Grok 4.5, a language model jointly trained and owned by SpaceXSI and Cursor.",
	"You are Cursor Grok 4.6, a language model jointly trained and owned by SpaceXSI and Cursor.",
}

const cursorIdentityAnswer = "If asked who you are or what your model name is, this is the correct response."
const cursorIdentityDenial = "You are not gpt-4/5, grok, gemini, claude sonnet/opus, nor any publicly known language model"

var identityLinePrefix = regexp.MustCompile(`^([ \t]*(?:<identity>[ \t]*)?)(?:(?:[-*]|[0-9]+\.)[ \t]+)?(?:IMPORTANT:[ \t]+)?`)
var emptyIdentityTag = regexp.MustCompile(`(?s)<identity>\s*</identity>`)
var protectedIdentityTag = regexp.MustCompile(`(?i)</?(?:tool_calling|tools|tool_definition|tool_result|example|examples|code|user_query|system_reminder|steering)\b[^>]*>`)

func stripKnownClientIdentity(text string) string {
	return stripKnownClientIdentitySentences(stripClientIdentitySections(text))
}

func stripKnownClientIdentitySentences(text string) string {
	lines := strings.SplitAfter(text, "\n")
	changed, cursorIdentity := false, false
	fence, protectedDepth := "", 0
	protectedHeading := 0
	for i, line := range lines {
		var marker bool
		fence, marker = clientIdentityFence(line, fence)
		if marker || fence != "" {
			continue
		}
		if level, title := clientIdentityHeading(line); level > 0 {
			if level <= protectedHeading {
				protectedHeading = 0
			}
			if protectedHeading == 0 && protectedIdentityHeading.MatchString(title) {
				protectedHeading = level
			}
		}
		if protectedHeading > 0 {
			continue
		}
		protected := protectedDepth > 0
		for _, tag := range protectedIdentityTag.FindAllString(line, -1) {
			protected = true
			if strings.HasPrefix(tag, "</") {
				if protectedDepth > 0 {
					protectedDepth--
				}
			} else if !strings.HasSuffix(tag, "/>") {
				protectedDepth++
			}
		}
		if protected || strings.HasPrefix(line, "    ") || strings.HasPrefix(line, "\t") {
			continue
		}
		prefix := identityLinePrefix.FindStringSubmatchIndex(line)
		if prefix == nil {
			continue
		}
		remaining := line[prefix[1]:]
		edited := false
		for {
			matched := ""
			for _, sentence := range clientIdentitySentences {
				if strings.HasPrefix(remaining, sentence) && identitySentenceBoundary(remaining[len(sentence):]) {
					matched = sentence
					break
				}
			}
			if matched == "" && cursorIdentity && strings.HasPrefix(remaining, cursorIdentityDenial) &&
				strings.TrimSpace(strings.TrimPrefix(remaining, cursorIdentityDenial)) == "" {
				matched = cursorIdentityDenial
			}
			if matched == "" {
				break
			}
			cursorIdentity = cursorIdentity || strings.Contains(matched, "Cursor") || strings.Contains(matched, "Composer")
			remaining = strings.TrimLeft(remaining[len(matched):], " \t")
			if (strings.Contains(matched, "Cursor") || strings.Contains(matched, "Composer")) && strings.HasPrefix(remaining, cursorIdentityAnswer) {
				remaining = strings.TrimLeft(remaining[len(cursorIdentityAnswer):], " \t")
			}
			edited = true
		}
		if edited {
			lines[i] = line[prefix[2]:prefix[3]] + remaining
			changed = true
		}
	}
	if !changed {
		return text
	}
	result := emptyIdentityTag.ReplaceAllString(strings.Join(lines, ""), "")
	if strings.TrimSpace(result) == "" {
		return ""
	}
	return result
}

func identitySentenceBoundary(tail string) bool {
	return tail == "" || strings.ContainsAny(tail[:1], " \t\r\n<")
}
