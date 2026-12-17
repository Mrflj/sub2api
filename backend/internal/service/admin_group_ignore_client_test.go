//go:build unit

package service

import (
	"context"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestAdminGroupIgnoreClientSystemPrompt(t *testing.T) {
	for _, platform := range []string{PlatformOpenAI, PlatformAnthropic, PlatformGemini, PlatformAntigravity, PlatformComposite} {
		t.Run(platform, func(t *testing.T) {
			active := platform == PlatformOpenAI || platform == PlatformAnthropic
			repo := &groupRepoStubForAdmin{}
			invalidator := &authCacheInvalidatorStub{}
			svc := &adminServiceImpl{groupRepo: repo, authCacheInvalidator: invalidator}
			got, err := svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "default", Platform: platform, RateMultiplier: 1})
			require.NoError(t, err)
			require.False(t, got.IgnoreClientSystemPrompt)
			got, err = svc.CreateGroup(context.Background(), &CreateGroupInput{Name: "policy", Platform: platform, RateMultiplier: 1, IgnoreClientSystemPrompt: true})
			require.NoError(t, err)
			require.Equal(t, active, got.IgnoreClientSystemPrompt)
			got.ID = 9
			repo.getByID = got
			enabled := true
			got, err = svc.UpdateGroup(context.Background(), 9, &UpdateGroupInput{IgnoreClientSystemPrompt: &enabled})
			require.NoError(t, err)
			require.Equal(t, active, got.IgnoreClientSystemPrompt)
			got, err = svc.UpdateGroup(context.Background(), 9, &UpdateGroupInput{Name: "renamed"})
			require.NoError(t, err)
			require.Equal(t, active, got.IgnoreClientSystemPrompt, "omitted means preserve")
			enabled = false
			got, err = svc.UpdateGroup(context.Background(), 9, &UpdateGroupInput{IgnoreClientSystemPrompt: &enabled})
			require.NoError(t, err)
			require.False(t, got.IgnoreClientSystemPrompt)
			require.Equal(t, []int64{9, 9, 9}, invalidator.groupIDs)
		})
	}
}
