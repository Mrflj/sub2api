package groupprompt

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tidwall/gjson"
)

type ignoreClientSystemPromptKey struct{}

// WithIgnoreClientSystemPrompt binds the authenticated group policy, not client data.
func WithIgnoreClientSystemPrompt(ctx context.Context, enabled bool) context.Context {
	return context.WithValue(ctx, ignoreClientSystemPromptKey{}, enabled)
}

func IgnoreClientSystemPromptFromContext(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	enabled, _ := ctx.Value(ignoreClientSystemPromptKey{}).(bool)
	return enabled
}

// StripClientSystemPrompt removes recognized client identity sentences, not the
// system prompt itself. Tool instructions, unknown identities and all non-system
// content are kept. Apply before adding the server-managed group prompt.
func StripClientSystemPrompt(body []byte, format string) ([]byte, error) {
	if format != "responses" && format != "messages" && format != "chat" {
		return body, nil
	}
	if !json.Valid(body) || !gjson.ParseBytes(body).IsObject() {
		return nil, errors.New("system prompt policy requires a JSON object request")
	}
	field := "messages"
	if format == "responses" {
		field = "input"
	}
	next, _, _ := rewriteIdentityObject(body, func(key string, value gjson.Result) ([]byte, bool, bool) {
		switch key {
		case "system", "instructions":
			return rewriteIdentityContent(value)
		case field:
			if !value.IsArray() {
				return nil, false, false
			}
			raw, changed, _ := rewriteIdentityArray(value, func(item gjson.Result) ([]byte, bool, bool) {
				role, kind := item.Get("role").String(), item.Get("type").String()
				if !item.IsObject() || (role != "system" && role != "developer") ||
					(format == "responses" && kind != "" && kind != "message") {
					return nil, false, false
				}
				empty := true
				raw, changed, _ := rewriteIdentityObject([]byte(item.Raw), func(key string, content gjson.Result) ([]byte, bool, bool) {
					if key != "content" {
						return nil, false, false
					}
					updated, edited, removed := rewriteIdentityContent(content)
					empty = empty && removed
					return updated, edited, false
				})
				if changed && empty && hasOtherIdentityFields(item, "role", "type", "content", "cache_control") {
					return nil, false, false
				}
				return raw, changed, changed && empty
			})
			return raw, changed, false
		}
		return nil, false, false
	})
	return next, nil
}

type identityJSONRewrite func(gjson.Result) (raw []byte, changed, remove bool)

// Rebuild only changed containers. Retaining raw values preserves unknown fields,
// numeric representations, order and duplicate keys without traversing them.
func rewriteIdentityObject(raw []byte, rewrite func(string, gjson.Result) ([]byte, bool, bool)) ([]byte, bool, bool) {
	var members []string
	changed := false
	gjson.ParseBytes(raw).ForEach(func(key, value gjson.Result) bool {
		updated, edited, remove := rewrite(key.String(), value)
		changed = changed || edited
		if !edited {
			updated = []byte(value.Raw)
		}
		if !remove {
			members = append(members, key.Raw+":"+string(updated))
		}
		return true
	})
	if !changed {
		return raw, false, false
	}
	return []byte("{" + strings.Join(members, ",") + "}"), true, false
}

func rewriteIdentityArray(value gjson.Result, rewrite identityJSONRewrite) ([]byte, bool, bool) {
	var items []string
	changed := false
	value.ForEach(func(_, item gjson.Result) bool {
		updated, edited, remove := rewrite(item)
		changed = changed || edited
		if !edited {
			updated = []byte(item.Raw)
		}
		if !remove {
			items = append(items, string(updated))
		}
		return true
	})
	if !changed {
		return []byte(value.Raw), false, false
	}
	return []byte("[" + strings.Join(items, ",") + "]"), true, len(items) == 0
}

func rewriteIdentityContent(value gjson.Result) ([]byte, bool, bool) {
	if value.Type == gjson.String {
		text := stripKnownClientIdentity(value.String())
		if text == value.String() {
			return nil, false, false
		}
		raw, _ := json.Marshal(text)
		return raw, true, strings.TrimSpace(text) == ""
	}
	if !value.IsArray() {
		return nil, false, false
	}
	return rewriteIdentityArray(value, func(block gjson.Result) ([]byte, bool, bool) {
		kind := block.Get("type").String()
		if !block.IsObject() || (kind != "text" && kind != "input_text") || block.Get("text").Type != gjson.String {
			return nil, false, false
		}
		empty := true
		raw, changed, _ := rewriteIdentityObject([]byte(block.Raw), func(key string, text gjson.Result) ([]byte, bool, bool) {
			if key != "text" || text.Type != gjson.String {
				return nil, false, false
			}
			updated, edited, removed := rewriteIdentityContent(text)
			empty = empty && removed
			return updated, edited, false
		})
		if changed && empty && hasOtherIdentityFields(block, "type", "text", "cache_control") {
			return nil, false, false
		}
		return raw, changed, changed && empty
	})
}

// Unknown content-bearing extensions must not disappear with an empty text item.
func hasOtherIdentityFields(value gjson.Result, allowed ...string) bool {
	other := false
	value.ForEach(func(key, _ gjson.Result) bool {
		for _, name := range allowed {
			if key.String() == name {
				return true
			}
		}
		other = true
		return false
	})
	return other
}
