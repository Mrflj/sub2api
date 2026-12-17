//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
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
	require.Equal(t, []string{"text", "image", "audio"}, desc.InputModalities)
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
		require.Equal(t, "max", normalizeOpenAIReasoningEffortForModel("max", other))
		require.Equal(t, "ultra", normalizeOpenAIReasoningEffortForModel("ultra", other))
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

// A catalog addition must not advertise an effort that forwarding downgrades.
func TestDefaultOpenAIModelEffortsMatchForwarding(t *testing.T) {
	for _, model := range openai.DefaultModels {
		for _, effort := range model.ReasoningEfforts {
			t.Run(model.ID+"/"+effort, func(t *testing.T) {
				require.Equal(t, effort, normalizeOpenAIReasoningEffortForModel(effort, model.ID))
			})
		}
	}
}

func TestGPT63ReasoningIdentityAndConversions(t *testing.T) {
	const base = "gpt-6.3-astra"
	require.Contains(t, openai.DefaultModelIDs(), base)
	for _, suffix := range []string{"", "-low", "-medium", "-high", "-xhigh", "-max", "-openai-compact", "-2026-12-11"} {
		model := "openai/" + strings.ToUpper(base+suffix)
		require.Equal(t, base, normalizeCodexModel(model))
		if suffix == "-2026-12-11" {
			require.Equal(t, base+suffix, NormalizeOpenAICompatRequestedModel(model))
		} else {
			require.Equal(t, base, NormalizeOpenAICompatRequestedModel(model))
		}
		require.Equal(t, base, normalizeGPT63PricingModel(model))
		require.Equal(t, "max", normalizeOpenAIReasoningEffortForModel(" MAX ", model))
	}
	for _, effort := range []string{"low", "medium", "high", "xhigh", "max"} {
		t.Run(effort, func(t *testing.T) {
			req := &apicompat.AnthropicRequest{Model: base + "-" + effort}
			applyOpenAICompatModelNormalization(req)
			converted, err := apicompat.AnthropicToResponses(req)
			require.NoError(t, err)
			require.Equal(t, base, converted.Model)
			require.Equal(t, effort, converted.Reasoning.Effort)
			chat, err := apicompat.ChatCompletionsToResponses(&apicompat.ChatCompletionsRequest{Model: base, ReasoningEffort: effort})
			require.NoError(t, err)
			require.Equal(t, effort, chat.Reasoning.Effort)
			require.NoError(t, validateGPT61CompatRequest([]byte(`{"reasoning":{"effort":"`+effort+`"}}`), base))
		})
	}
	// Date aliases identify the model, not an effort to inject into the request.
	dated := &apicompat.AnthropicRequest{Model: base + "-2026-12-11"}
	applyOpenAICompatModelNormalization(dated)
	require.Nil(t, dated.OutputConfig)
	for _, effort := range []string{"none", "minimal"} {
		for _, body := range []string{`{"reasoning":{"effort":"` + effort + `"}}`, `{"reasoning_effort":"` + effort + `"}`, `{"output_config":{"effort":"` + effort + `"}}`, `{"model":"` + base + "-" + effort + `"}`} {
			require.ErrorContains(t, validateGPT61CompatRequest([]byte(body), base), "does not support reasoning effort")
		}
		_, err := apicompat.ChatCompletionsToResponses(&apicompat.ChatCompletionsRequest{Model: base, ReasoningEffort: effort})
		require.Error(t, err)
	}
	for _, model := range []string{"gpt-6.3-sol", "gpt-6.3-astra-pro", "gpt-6.3-astra-preview", "gpt-6.3-astral", "gpt-6.30-astra"} {
		require.Empty(t, openai.GPT63ModelID(model))
		require.Empty(t, normalizeKnownOpenAICodexModel(model))
		require.Equal(t, "max", normalizeOpenAIReasoningEffortForModel("max", model))
	}
}

func TestGPT63CodexCatalogAndExplicitPolicy(t *testing.T) {
	const model = "gpt-6.3-astra"
	descriptor := newConfiguredCodexModelDescriptor(model)
	var levels []string
	for _, level := range descriptor.SupportedReasoningLevels {
		levels = append(levels, level.Effort)
	}
	require.Equal(t, []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}, levels)
	require.Equal(t, "medium", *descriptor.DefaultReasoningLevel)
	require.True(t, configuredCodexSupportsPriorityServiceTier(model))
	require.False(t, openAIModelSupportsUltrafast(model))
	require.NotNil(t, descriptor.MultiAgentReasoningEffort)
	require.Equal(t, "xhigh", *descriptor.MultiAgentReasoningEffort)
	for _, tier := range descriptor.ServiceTiers {
		require.NotEqual(t, "ultrafast", tier.ID)
	}
	body := []byte(`{"model":"gpt-6.3-astra","reasoning":{"effort":"max"}}`)
	limited, changed, err := ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDowngrade, model)
	require.NoError(t, err)
	require.True(t, changed)
	require.Equal(t, "high", gjson.GetBytes(limited, "reasoning.effort").String())
	_, _, err = ApplyOpenAIReasoningEffortPolicy(body, "high", nil, ReasoningEffortOverLimitDeny, model)
	require.True(t, IsReasoningEffortPolicyDenied(err))
}

func TestGPT63MappedResponsesToChatPreservesMax(t *testing.T) {
	account := passthroughArgsFallbackAccount()
	account.Credentials["model_mapping"] = map[string]any{"public": "gpt-6.3-astra"}
	body := []byte(`{"model":"public","input":"hi","temperature":0.3,"top_p":0.8,"reasoning":{"effort":"max"}}`)
	captured := &httpUpstreamRecorder{err: errors.New("capture outbound request")}
	svc := &OpenAIGatewayService{cfg: passthroughArgsTestConfig(), httpUpstream: captured}
	_, err := svc.forwardResponsesViaRawChatCompletions(context.Background(), adaptiveProtocolTestContext("/v1/responses", body), account, body, time.Now())
	require.Error(t, err)
	var outbound map[string]any
	require.NoError(t, json.Unmarshal(captured.lastBody, &outbound))
	require.Equal(t, "gpt-6.3-astra", outbound["model"])
	require.Equal(t, "max", outbound["reasoning_effort"])
	require.NotContains(t, outbound, "temperature")
	require.NotContains(t, outbound, "top_p")
}

func TestGPT63WebSocketUsagePreservesMaxAfterMapping(t *testing.T) {
	body := []byte(`{"type":"response.create","model":"public","reasoning":{"effort":"max"}}`)
	meta := newOpenAIWSPassthroughUsageMeta("public", body)
	meta.initFromFirstFrame(body, "gpt-6.3-astra")
	meta.captureRequestedReasoningEffort(body, "public")
	require.Equal(t, "max", *meta.reasoningEffort.Load())
	require.Equal(t, "max", *meta.requestedReasoningEffort.Load())
	meta.updateFromResponseCreate(body, "gpt-6.3-astra", "public")
	require.Equal(t, "max", *meta.reasoningEffort.Load())
}
