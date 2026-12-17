package groupprompt

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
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

// StripClientSystemPrompt removes only protocol-level client instructions.
// User text, tool definitions/results, encrypted checkpoints and unknown fields
// are not traversed or rewritten. Apply BEFORE adding server-managed prompts.
func StripClientSystemPrompt(body []byte, format string) ([]byte, error) {
	if format != "responses" && format != "messages" && format != "chat" {
		return body, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(body, &obj); err != nil || obj == nil {
		return nil, errors.New("system prompt policy requires a JSON object request")
	}
	next := body
	// Be defensive about top-level fields from clients mixing protocol shapes.
	for _, field := range []string{"system", "instructions"} {
		for gjson.GetBytes(next, field).Exists() {
			var err error
			next, err = sjson.DeleteBytes(next, field)
			if err != nil {
				return nil, err
			}
		}
	}
	field := "messages"
	if format == "responses" {
		field = "input"
	}
	value := gjson.GetBytes(next, field)
	if !value.IsArray() {
		return next, nil
	}
	items := value.Array()
	kept := make([]json.RawMessage, 0, len(items))
	removed := false
	for _, item := range items {
		role := item.Get("role").String()
		kind := item.Get("type").String()
		if (role == "system" || role == "developer") &&
			(format != "responses" || kind == "" || kind == "message") {
			removed = true
			continue
		}
		kept = append(kept, json.RawMessage(item.Raw))
	}
	if !removed {
		return next, nil
	}
	raw, err := json.Marshal(kept)
	if err != nil {
		return nil, err
	}
	return sjson.SetRawBytes(next, field, raw)
}
