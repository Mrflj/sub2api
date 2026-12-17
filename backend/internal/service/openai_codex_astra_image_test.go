package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestBuildCodexModelsManifestForGroupCorrectsOfficialAstraStaleModalities(t *testing.T) {
	t.Parallel()

	const groupID int64 = 780
	account := Account{
		ID:          1,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test"},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"gpt-6-astra": {ID: "gpt-6-astra", InputModalities: []string{"text"}},
		},
	})

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {account}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformOpenAI},
		"",
		[]string{"gpt-6-astra"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text", "image"}, models[0]["input_modalities"])
}

func TestBuildCodexModelsManifestForGroupOverridesCompatibleAstraTextOnlyMetadata(t *testing.T) {
	t.Parallel()

	const groupID int64 = 781
	account := Account{
		ID:          2,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.test/v1"},
	}
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{
		Models: map[string]UpstreamModelMetadata{
			"gpt-6-astra": {ID: "gpt-6-astra", InputModalities: []string{"text"}},
		},
	})

	svc := &GatewayService{accountRepo: codexModelsVisibilityAccountRepo{
		byGroup: map[int64][]Account{groupID: {account}},
	}}

	body, err := svc.BuildCodexModelsManifestForGroup(
		context.Background(),
		&Group{ID: groupID, Platform: PlatformOpenAI},
		"",
		[]string{"gpt-6-astra"},
	)
	require.NoError(t, err)
	models := decodeCodexManifestModels(t, body)
	require.Len(t, models, 1)
	require.Equal(t, []any{"text", "image"}, models[0]["input_modalities"])
}

func TestCodexModelsGPT63AstraImageInput(t *testing.T) {
	t.Parallel()
	for _, slug := range []string{"gpt-6.3-astra", "openai/gpt-6.3-astra-high", "GPT_6.3_ASTRA", "gpt-6.3-astra-2026-12-11", "gpt-6.3-astra-max", "gpt-6.3-astra-openai-compact"} {
		require.True(t, isOpenAICodexImageInputModel(slug), slug)
	}
	for _, slug := range []string{"gpt-6.3", "gpt-6.3-sol", "gpt-6.3-astra-pro", "gpt-6.3-astral", "gpt-6.3-astra-preview", "gpt-6.30-astra", "gpt-5.3-codex-spark", "gpt-image-2"} {
		require.False(t, isOpenAICodexImageInputModel(slug), slug)
	}
	for _, host := range []string{"", "https://relay.example.test/v1"} {
		account := newCodexModelsAPIKeyTestAccount(host)
		manifest := &OpenAIModelsResponse{Body: []byte(`{"models":[
            {"slug":"gpt-6.3-astra","input_modalities":["text"],"supports_image_detail_original":false,"custom":42},
            {"slug":"gpt-6.3-astra-max","input_modalities":null,"supports_image_detail_original":true},
            {"slug":"gpt-6.3-astral","input_modalities":["text"]}
        ]}`)}
		require.NoError(t, (&OpenAIGatewayService{}).CompleteAPIKeyCodexModelsManifestForClient(manifest, account))
		models := decodeCodexManifestModels(t, manifest.Body)
		require.Len(t, models, 3)
		require.Equal(t, []any{"text", "image"}, models[0]["input_modalities"])
		require.Equal(t, false, models[0]["supports_image_detail_original"])
		require.EqualValues(t, 42, models[0]["custom"])
		require.Contains(t, models[1]["input_modalities"], "text")
		require.Contains(t, models[1]["input_modalities"], "image")
		require.Equal(t, true, models[1]["supports_image_detail_original"])
		require.Equal(t, []any{"text"}, models[2]["input_modalities"])
	}
}

func TestCodexModelsOAuthImageInputAfterAliasProjection(t *testing.T) {
	t.Parallel()
	group := &Group{ID: 782, Platform: PlatformOpenAI}
	account := Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
		Credentials: map[string]any{"model_mapping": map[string]any{"camera": "gpt-6.3-astra", "added": "gpt-6.2-sol"}},
	}
	svc := &OpenAIGatewayService{accountRepo: codexModelsVisibilityAccountRepo{byGroup: map[int64][]Account{group.ID: {account}}}}
	const upstream = `{"models":[{"slug":"gpt-6.3-astra","input_modalities":["text"],"custom":"preserved"}]}`
	manifest := &OpenAIModelsResponse{Body: []byte(upstream), ETag: CodexModelsManifestETag([]byte(upstream))}
	require.NoError(t, ApplyPinnedCodexModelsMapping(manifest, &account, group))
	require.NoError(t, svc.MergeGroupConfiguredCodexModels(context.Background(), group, manifest, manifest.ETag))
	require.False(t, manifest.NotModified)
	models := decodeCodexManifestModels(t, manifest.Body)
	require.Len(t, models, 2)
	require.Equal(t, "camera", models[0]["slug"])
	require.Equal(t, "preserved", models[0]["custom"])
	require.Equal(t, []any{"text", "image"}, models[0]["input_modalities"])
	require.Equal(t, "added", models[1]["slug"])
	require.Contains(t, models[1]["input_modalities"], "text")
		require.Contains(t, models[1]["input_modalities"], "image")
	require.Equal(t, CodexModelsManifestETag(manifest.Body), manifest.ETag)
}

func TestCodexModelsPinnedOAuthImageInputUsesSelectedAccount(t *testing.T) {
	t.Parallel()
	mapped := func(id int64, target string) Account {
		return Account{ID: id, Platform: PlatformOpenAI, Type: AccountTypeOAuth,
			Credentials: map[string]any{"model_mapping": map[string]any{"camera": target}}}
	}
	vision, text := mapped(1, "gpt-6.3-astra"), mapped(2, "text-only")
	svc := &OpenAIGatewayService{accountRepo: codexModelsVisibilityAccountRepo{byGroup: map[int64][]Account{783: {vision, text}}}}
	const body = `{"models":[{"slug":"gpt-6.3-astra","input_modalities":["text"]},{"slug":"text-only","input_modalities":["text"]}]}`
	for _, tc := range []struct {
		account Account
		want    []any
	}{{vision, []any{"text", "image"}}, {text, []any{"text"}}} {
		group := &Group{ID: 783, Platform: PlatformOpenAI, CodexModelsManifestConfig: GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{tc.account.ID}}}
		manifest := &OpenAIModelsResponse{Body: []byte(body)}
		require.NoError(t, ApplyPinnedCodexModelsMapping(manifest, &tc.account, group))
		require.NoError(t, svc.MergeGroupConfiguredCodexModels(context.Background(), group, manifest, ""))
		models := decodeCodexManifestModels(t, manifest.Body)
		require.Len(t, models, 1)
		require.Equal(t, "camera", models[0]["slug"])
		require.Equal(t, tc.want, models[0]["input_modalities"], tc.account.ID)
	}
}

func TestCodexModelsImageInputSurvivesSourceCacheAndConversion(t *testing.T) {
	t.Parallel()
	const slug = "gpt-6.3-astra"
	const live = `{"models":[{"slug":"gpt-6.3-astra","input_modalities":["text"],"custom":42}]}`
	account := newCodexModelsAPIKeyTestAccount("https://relay.example.test/v1")
	account.SetUpstreamModelMetadataSnapshot(UpstreamModelMetadataSnapshot{Models: map[string]UpstreamModelMetadata{
		slug: {ID: slug, InputModalities: []string{"text"}},
	}})
	svc := &OpenAIGatewayService{accountRepo: codexModelsVisibilityAccountRepo{}}
	group := &Group{ID: 784, Platform: PlatformOpenAI}
	raw := []byte(live)
	oldETag := CodexModelsManifestETag(raw)
	oauth := &OpenAIModelsResponse{Body: raw, ETag: oldETag}
	require.NoError(t, svc.MergeGroupConfiguredCodexModels(context.Background(), group, oauth, oldETag))
	require.False(t, oauth.NotModified)
	require.NotEqual(t, oldETag, oauth.ETag)
	require.Equal(t, live, string(raw), "shared OAuth source must not change")
	require.Equal(t, []any{"text", "image"}, decodeCodexManifestModels(t, oauth.Body)[0]["input_modalities"])
	require.NoError(t, svc.MergeGroupConfiguredCodexModels(context.Background(), group, oauth, oauth.ETag))
	require.True(t, oauth.NotModified)

	standard := &OpenAIModelsResponse{Body: raw, upstreamSourceBody: []byte(`{"object":"list","data":[{"id":"gpt-6.3-astra"}]}`), convertedFromOpenAIModelList: true}
	require.NoError(t, svc.CompleteAPIKeyCodexModelsManifestForClient(standard, account))
	require.Equal(t, []any{"text", "image"}, decodeCodexManifestModels(t, standard.Body)[0]["input_modalities"])
	require.Equal(t, CodexModelsManifestETag(standard.Body), standard.ETag)
}

func TestCodexModelsImageInputRespectsPassthrough(t *testing.T) {
	t.Parallel()
	for _, passthrough := range []bool{true, false} {
		account := newCodexModelsAPIKeyTestAccount("https://relay.example.test/v1")
		account.Extra = map[string]any{"openai_passthrough": passthrough}
		account.Credentials["model_mapping"] = map[string]any{"camera": "gpt-6.3-astra"}
		want := []any{"text", "image"}
		if passthrough {
			// Passthrough keeps the source name and ignores stale mapping targets.
			want = []any{"text"}
		}
		const live = `{"models":[{"slug":"camera","input_modalities":["text"]},{"slug":"gpt-6.3-astra","input_modalities":["text"]}]}`
		const list = `{"data":[{"id":"camera"},{"id":"gpt-6.3-astra"}]}`
		for _, manifest := range []*OpenAIModelsResponse{
			{Body: []byte(live)},
			{Body: []byte(live), upstreamSourceBody: []byte(list), convertedFromOpenAIModelList: true},
		} {
			require.NoError(t, (&OpenAIGatewayService{}).CompleteAPIKeyCodexModelsManifestForClient(manifest, account))
			models := decodeCodexManifestModels(t, manifest.Body)
			require.Len(t, models, 2)
			require.Equal(t, want, models[0]["input_modalities"], "passthrough=%v, converted=%v", passthrough, manifest.convertedFromOpenAIModelList)
			require.Contains(t, models[1]["input_modalities"], "text")
		require.Contains(t, models[1]["input_modalities"], "image")
		}
		body, err := buildCodexModelsManifestForAccounts(PlatformOpenAI, []string{"camera"}, []Account{*account}, nil, nil, true)
		require.NoError(t, err)
		require.Equal(t, want, decodeCodexManifestModels(t, body)[0]["input_modalities"], "group passthrough=%v", passthrough)
	}
}
