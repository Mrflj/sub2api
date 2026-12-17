package repository

import (
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestGroupEntityToService_PreservesIgnoreClientSystemPrompt(t *testing.T) {
	got := groupEntityToService(&dbent.Group{ID: 1, Name: "policy", Platform: service.PlatformOpenAI, IgnoreClientSystemPrompt: true})
	require.NotNil(t, got)
	require.True(t, got.IgnoreClientSystemPrompt)
}
