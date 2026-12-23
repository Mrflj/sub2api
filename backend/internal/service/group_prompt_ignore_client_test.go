package service

import (
	"context"
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/pkg/groupprompt"
	"github.com/stretchr/testify/require"
	"strings"
	"testing"
)

func TestGroupPromptIgnoreClientWSFrames(t *testing.T) {
	for _, prefix := range []bool{false, true} {
		ctx := groupprompt.WithIgnoreClientSystemPrompt(context.Background(), true)
		if prefix {
			ctx = groupprompt.WithConfig(ctx, groupprompt.Config{Enabled: true, Content: "GROUP_SYSTEM"})
		}
		for i := 0; i < 2; i++ {
			raw := []byte(`{"type":"response.create","instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition. Use exec with raw JavaScript.\n<identity>REWORDED_WS_IDENTITY</identity>","input":[{"role":"developer","content":"## Identity\nREWORDED_WS_IDENTITY\n## Tools\nKeep TOOL_RULE."},{"role":"user","content":"USER_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}],"tools":[{"type":"function","name":"exec"}]}`)
			require.NoError(t, prependOpenAIWSGroupPrompt(ctx, &raw, "m"))
			require.NotContains(t, string(raw), "You are Devin, a powerful agentic AI coding assistant created by Cognition.")
			require.NotContains(t, string(raw), "REWORDED_WS_IDENTITY")
			require.Contains(t, string(raw), "USER_BODY")
			require.Contains(t, string(raw), "ENCRYPTED")
			require.Contains(t, string(raw), "exec")
			require.Contains(t, string(raw), "Use exec with raw JavaScript.")
			require.Contains(t, string(raw), "TOOL_RULE")
			require.Equal(t, prefix, containsGroupPrompt(raw))
		}
		for _, raw := range []string{`{"type":"response.cancel","instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition."}`, `{"type":"input_audio_buffer.append","audio":"RAW"}`} {
			got, err := applyOpenAIWSGroupPrompt(ctx, []byte(raw), "m")
			require.NoError(t, err)
			require.Equal(t, raw, string(got))
		}
		invalid := []byte(`{"type":"response.create","input":`)
		before := string(invalid)
		require.Error(t, prependOpenAIWSGroupPrompt(ctx, &invalid, "m"))
		require.Equal(t, before, string(invalid))
	}
}
func containsGroupPrompt(raw []byte) bool {
	var obj map[string]json.RawMessage
	_ = json.Unmarshal(raw, &obj)
	var instructions string
	_ = json.Unmarshal(obj["instructions"], &instructions)
	return strings.HasPrefix(instructions, "GROUP_SYSTEM")
}

func TestGroupPromptIgnoreClientAuthSnapshotAndDuplicate(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		id := int64(51)
		key := &APIKey{ID: 83, UserID: 41, GroupID: &id, Key: "fixture-policy-key", Status: StatusActive, User: &User{ID: 41, Status: StatusActive}, Group: &Group{ID: id, Name: "policy", Platform: PlatformOpenAI, Status: StatusActive, Hydrated: true, IgnoreClientSystemPrompt: enabled}}
		svc := &APIKeyService{}
		b, err := json.Marshal(&APIKeyAuthCacheEntry{Snapshot: svc.snapshotFromAPIKey(context.Background(), key)})
		require.NoError(t, err)
		var cached APIKeyAuthCacheEntry
		require.NoError(t, json.Unmarshal(b, &cached))
		got, used, err := svc.applyAuthCacheEntry(key.Key, &cached)
		require.NoError(t, err)
		require.True(t, used)
		require.Equal(t, enabled, got.Group.IgnoreClientSystemPrompt)
		cloned := cloneGroupForDuplicate(key.Group, "")
		require.Equal(t, enabled, cloned.IgnoreClientSystemPrompt)
		cached.Snapshot.Version = 37
		_, used, err = svc.applyAuthCacheEntry(key.Key, &cached)
		require.NoError(t, err)
		require.False(t, used, "pre-policy snapshots must be invalidated")
	}
}
