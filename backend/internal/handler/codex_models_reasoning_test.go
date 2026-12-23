package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestCodexModelsAlwaysAdvertiseAllReasoningLevelsAndLocalImageInput(t *testing.T) {
	gin.SetMode(gin.TestMode)
	want := []string{"none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra"}
	for _, discovery := range []string{"configured", "scheduled", "pinned", "generated"} {
		t.Run(discovery, func(t *testing.T) {
			account := newPinnedCodexAccount(1, service.StatusActive, true, false)
			group := &service.Group{ID: 191, Platform: service.PlatformOpenAI}
			const source = `{"models":[{"slug":"gpt-6.2-sol","default_reasoning_level":"high","supported_reasoning_levels":[{"effort":"high"}],"input_modalities":["text"],"context_window":123456,"custom_capability":"keep"},{"slug":"gpt-6.3-astra","input_modalities":["text"]},{"slug":"custom-coder","input_modalities":["text"],"default_reasoning_level":"none","supported_reasoning_levels":[]}]}`
			if discovery == "configured" || discovery == "generated" {
				account.Credentials["model_mapping"] = map[string]any{"gpt-6.2-sol": "gpt-6.2-sol", "custom-coder": "upstream-model", "gpt-6.3-astra": "gpt-6.3-astra"}
				reasoning := false
				account.SetUpstreamModelMetadataSnapshot(service.UpstreamModelMetadataSnapshot{Models: map[string]service.UpstreamModelMetadata{
					"gpt-6.2-sol":    {ID: "gpt-6.2-sol", Reasoning: &reasoning},
					"upstream-model": {ID: "upstream-model", Reasoning: &reasoning},
					"gpt-6.3-astra":  {ID: "gpt-6.3-astra", InputModalities: []string{"text"}},
				}})
			}
			if discovery == "pinned" {
				group.CodexModelsManifestConfig = service.GroupCodexModelsManifestConfig{Enabled: true, AccountIDs: []int64{1}}
			}
			upstream := &codexModelsPinnedHTTPUpstream{bodies: map[int64]string{1: source}}
			h := newPinnedCodexTestHandler([]service.Account{account}, upstream, 3)
			var request func(string) *httptest.ResponseRecorder
			if discovery == "generated" {
				group.Platform = service.PlatformComposite
				gateway := newGatewayModelsHandlerForTest(&gatewayModelsAccountRepoStub{byGroup: map[int64][]service.Account{group.ID: {account}}})
				request = func(etag string) *httptest.ResponseRecorder {
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					c.Request = httptest.NewRequest(http.MethodGet, "/models?client_version=0.147.0", nil)
					c.Request.Header.Set("If-None-Match", etag)
					c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{Group: group, GroupID: &group.ID})
					gateway.CodexModels(c)
					return rec
				}
			} else {
				request = func(etag string) *httptest.ResponseRecorder {
					return performCodexModelsRequestForGroup(t, h, group, etag)
				}
			}
			first := request("")
			require.Equal(t, http.StatusOK, first.Code, first.Body.String())
			var envelope struct {
				Models []map[string]any `json:"models"`
			}
			require.NoError(t, json.Unmarshal(first.Body.Bytes(), &envelope))
			require.Len(t, envelope.Models, 3)
			for _, model := range envelope.Models {
				switch model["slug"] {
				case "gpt-6.3-astra", "gpt-6.2-sol":
					require.Equal(t, []any{"text", "image"}, model["input_modalities"], model["slug"])
				case "custom-coder":
					require.Equal(t, []any{"text"}, model["input_modalities"])
				default:
					t.Fatalf("unexpected model %v", model["slug"])
				}
				var efforts []string
				for _, raw := range model["supported_reasoning_levels"].([]any) {
					level := raw.(map[string]any)
					efforts = append(efforts, level["effort"].(string))
					require.NotEmpty(t, level["description"])
				}
				t.Logf("%s: supported_reasoning_levels=%v", model["slug"], efforts)
				require.Equal(t, want, efforts, model["slug"])
			}
			if discovery == "pinned" || discovery == "scheduled" {
				model := envelope.Models[0]
				require.Equal(t, "high", model["default_reasoning_level"])
				require.Equal(t, "keep", model["custom_capability"])
				require.Equal(t, float64(123456), model["context_window"])
			}
			etag := first.Header().Get("ETag")
			require.Equal(t, service.CodexModelsManifestETag(first.Body.Bytes()), etag)
			cached := request("W/" + strings.TrimPrefix(etag, "W/"))
			require.Equal(t, http.StatusNotModified, cached.Code)
			require.Empty(t, cached.Body.String())
			stale := request(service.CodexModelsManifestETag([]byte(source)))
			require.Equal(t, http.StatusOK, stale.Code)
			require.Equal(t, first.Body.String(), stale.Body.String())
		})
	}
}
