package dto

import (
	"encoding/json"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestGroupMapperIgnoreClientSystemPrompt(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		group := &service.Group{ID: 3, Platform: service.PlatformAnthropic, IgnoreClientSystemPrompt: enabled}
		a, err := json.Marshal(GroupFromServiceAdmin(group))
		require.NoError(t, err)
		var obj map[string]any
		require.NoError(t, json.Unmarshal(a, &obj))
		require.Equal(t, enabled, obj["ignore_client_system_prompt"])
		u, err := json.Marshal(GroupFromService(group))
		require.NoError(t, err)
		require.NotContains(t, string(u), "ignore_client_system_prompt")
	}
}
