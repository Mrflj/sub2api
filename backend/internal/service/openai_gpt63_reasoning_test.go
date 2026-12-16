package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/openai"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestGPT63AstraReasoning(t *testing.T) {
	const model = "gpt-6.3-astra"
	want := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	require.Contains(t, openai.DefaultModelIDs(), model)
	for _, entry := range openai.DefaultModels {
		if entry.ID == model {
			require.Equal(t, want, entry.ReasoningEfforts)
		}
	}
	desc := newConfiguredCodexModelDescriptor(model)
	require.Equal(t, "GPT-6.3 Astra", desc.DisplayName)
	require.Equal(t, "medium", *desc.DefaultReasoningLevel)
	require.Equal(t, []string{"text", "image"}, desc.InputModalities)
	require.False(t, isOpenAICodexOriginalDetailModel(model))
	var levels []string
	for _, level := range desc.SupportedReasoningLevels {
		levels = append(levels, level.Effort)
	}
	require.Equal(t, want, levels)
	for _, effort := range want {
		alias := "openai/GPT_6.3_ASTRA_" + effort
		require.Equal(t, model, normalizeCodexModel(alias))
		require.Equal(t, effort, deriveOpenAIReasoningEffortFromModel(alias))
		for _, oauth := range []bool{false, true} {
			payload := createPelicanOpenAIPayload(model, oauth, "hello", effort)
			require.Equal(t, map[string]any{"effort": effort}, payload["reasoning"])
			body, err := json.Marshal(payload)
			require.NoError(t, err)
			require.Equal(t, &effort, extractOpenAIReasoningEffortFromBody(body, model))
		}
	}
	for _, suffix := range []string{"-2026-12-11", "-openai-compact"} {
		require.Equal(t, model, normalizeCodexModel("openai/"+model+suffix))
	}
	for _, other := range []string{"gpt-6.3", "gpt-6.3-astra-pro", "gpt-6.3-astral", "gpt-6.3-astra-preview", "gpt-6.30-astra", "gpt-6.3-sol"} {
		require.False(t, isOpenAICodexReasoningGPTModel(other), other)
		require.Equal(t, other, normalizeCodexModel(other))
		require.Equal(t, "xhigh", normalizeOpenAIReasoningEffortForModel("max", other))
		require.Empty(t, normalizeOpenAIReasoningEffortForModel("ultra", other))
	}
}

func TestAccountTestReasoningGPT63EffectiveTarget(t *testing.T) {
	const model = "gpt-6.3-astra"
	svc := &AccountTestService{}
	ctx := context.Background()
	want := AccountTestReasoning{SupportedReasoningLevels: []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}, DefaultReasoningLevel: "medium"}
	disabled := false
	for _, typ := range []string{AccountTypeOAuth, AccountTypeAPIKey} {
		account := &Account{Platform: PlatformOpenAI, Type: typ}
		require.Equal(t, want, svc.GetAccountTestReasoning(ctx, account, model))
		account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{
			model:   {Reasoning: &disabled},
			"other": {SupportedReasoningLevels: []string{"low", "high"}, DefaultReasoningLevel: "high"},
		}})
		account.Credentials = map[string]any{"model_mapping": map[string]any{"public": model, model: "other"}}
		require.Equal(t, want, svc.GetAccountTestReasoning(ctx, account, "public"))
		require.Equal(t, []string{"low", "high"}, svc.GetAccountTestReasoning(ctx, account, model).SupportedReasoningLevels)
		account.Extra["openai_passthrough"] = true
		require.Equal(t, want, svc.GetAccountTestReasoning(ctx, account, model))
		require.Equal(t, want, svc.GetAccountTestReasoning(ctx, account, "openai/GPT_6.3_ASTRA_MAX"))
		require.Empty(t, svc.GetAccountTestReasoning(ctx, account, "public").SupportedReasoningLevels)
	}
	claude := &Account{Platform: PlatformAnthropic}
	require.Empty(t, svc.GetAccountTestReasoning(ctx, claude, model).SupportedReasoningLevels)
	claude.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{model: {SupportedReasoningLevels: []string{"high"}}}})
	require.Equal(t, []string{"high"}, svc.GetAccountTestReasoning(ctx, claude, model).SupportedReasoningLevels)
}

func TestPelicanGPT63AstraPickerAndWireAgree(t *testing.T) {
	const model = "gpt-6.3-astra"
	for _, passthrough := range []bool{false, true} {
		account := newCodexModelsTestAccount()
		account.Extra = map[string]any{"openai_passthrough": passthrough}
		account.Credentials["model_mapping"] = map[string]any{"public": model, model: "older-target"}
		requested := "public"
		if passthrough {
			requested = model
		}
		repo := &openAIAccountTestRepo{mockAccountRepoForGemini: mockAccountRepoForGemini{accountsByID: map[int64]*Account{account.ID: account}}}
		upstream := &queuedHTTPUpstream{responses: []*http.Response{newJSONResponse(http.StatusOK, `data: {"type":"response.completed"}

`)}}
		svc := &AccountTestService{accountRepo: repo, httpUpstream: upstream}
		c, _ := newTestContext()
		evidence := &QualityBatchEvidence{}
		c.Request = c.Request.WithContext(withPelicanTestOptions(c.Request.Context(), pelicanTestOptions{qualityBatch: evidence}))
		require.Contains(t, svc.GetAccountTestReasoning(c.Request.Context(), account, requested).SupportedReasoningLevels, "ultra")
		require.NoError(t, svc.TestPelicanAccountConnection(c, account.ID, requested, "hello", "ultra"))
		require.Len(t, upstream.requests, 1)
		body, err := io.ReadAll(upstream.requests[0].Body)
		require.NoError(t, err)
		require.Equal(t, model, gjson.GetBytes(body, "model").String())
		require.Equal(t, model, evidence.MappedModel)
		require.Equal(t, "ultra", gjson.GetBytes(body, "reasoning.effort").String())
	}
}
