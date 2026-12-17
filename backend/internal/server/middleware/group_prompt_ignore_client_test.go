package middleware

import (
	"bytes"
	"compress/gzip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/groupprompt"
	"github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGroupPromptIgnoreClientHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, platform := range []string{service.PlatformOpenAI, service.PlatformAnthropic, service.PlatformGemini, service.PlatformAntigravity, service.PlatformComposite} {
		for _, enabled := range []bool{false, true} {
			for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses", "/v1/responses/compact", "/v1/responses/input_tokens", "/responses", "/backend-api/codex/responses"} {
				t.Run(platform+"/"+path+"/"+map[bool]string{true: "on", false: "off"}[enabled], func(t *testing.T) {
					body := `{"system":"CLIENT_SYSTEM","instructions":"CLIENT_SYSTEM","messages":[{"role":"system","content":"CLIENT_SYSTEM"},{"role":"developer","content":"CLIENT_SYSTEM"},{"role":"user","content":"USER_BODY"}],"input":[{"role":"system","content":"CLIENT_SYSTEM"},{"role":"developer","content":"CLIENT_SYSTEM"},{"role":"user","content":"USER_BODY"},{"type":"function_call_output","call_id":"call_1","output":"TOOL_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}]}`
					r := gin.New()
					id := int64(7)
					r.Use(func(c *gin.Context) {
						c.Set(string(ContextKeyAPIKey), &service.APIKey{GroupID: &id, Group: &service.Group{ID: id, Platform: platform, IgnoreClientSystemPrompt: enabled}})
					})
					r.Use(GroupPrompt(nil))
					r.POST(path, func(c *gin.Context) {
						got, err := io.ReadAll(c.Request.Body)
						require.NoError(t, err)
						active := enabled && (platform == service.PlatformOpenAI || platform == service.PlatformAnthropic)
						require.Equal(t, !active, strings.Contains(string(got), `"instructions":"CLIENT_SYSTEM"`))
						require.Equal(t, !active, strings.Contains(string(got), `"system":"CLIENT_SYSTEM"`))
						require.Contains(t, string(got), "USER_BODY")
						require.Contains(t, string(got), "TOOL_BODY")
						require.Contains(t, string(got), "ENCRYPTED")
						if !active {
							require.Equal(t, body, string(got))
						}
						c.Status(http.StatusOK)
					})
					w := httptest.NewRecorder()
					r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
					require.Equal(t, http.StatusOK, w.Code, w.Body.String())
				})
			}
		}
	}
}

func TestGroupPromptIgnoreClientWithServerPromptAndGzip(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/v1/messages", "/v1/chat/completions", "/v1/responses/compact"} {
		t.Run(path, func(t *testing.T) {
			r := gin.New()
			id := int64(7)
			r.Use(func(c *gin.Context) {
				c.Set(string(ContextKeyAPIKey), &service.APIKey{GroupID: &id, Group: &service.Group{Platform: service.PlatformOpenAI, IgnoreClientSystemPrompt: true}})
			})
			r.Use(GroupPrompt(service.NewSettingService(&groupPromptSettingsStub{}, nil)))
			r.POST(path, func(c *gin.Context) {
				got, err := httputil.ReadRequestBodyWithPrealloc(c.Request)
				require.NoError(t, err)
				require.NotContains(t, string(got), "CLIENT_SYSTEM")
				require.Contains(t, string(got), "group prefix")
				require.Contains(t, string(got), "USER_BODY")
				c.Status(http.StatusOK)
			})
			var buf bytes.Buffer
			z := gzip.NewWriter(&buf)
			_, err := z.Write([]byte(`{"system":"CLIENT_SYSTEM","instructions":"CLIENT_SYSTEM","messages":[{"role":"user","content":"USER_BODY"}],"input":"USER_BODY"}`))
			require.NoError(t, err)
			require.NoError(t, z.Close())
			req := httptest.NewRequest(http.MethodPost, path, &buf)
			req.Header.Set("Content-Encoding", "gzip")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}

func TestGroupPromptIgnoreClientWSContextAndInvalidBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	id := int64(7)
	r.Use(func(c *gin.Context) {
		c.Set(string(ContextKeyAPIKey), &service.APIKey{GroupID: &id, Group: &service.Group{Platform: service.PlatformAnthropic, IgnoreClientSystemPrompt: true}})
	})
	r.Use(GroupPrompt(nil))
	r.GET("/v1/responses", func(c *gin.Context) {
		require.True(t, groupprompt.IgnoreClientSystemPromptFromContext(c.Request.Context()))
		c.Status(http.StatusOK)
	})
	r.POST("/v1/responses", func(c *gin.Context) { t.Fatal("invalid JSON must not reach gateway") })
	r.POST("/v1/images/generations", func(c *gin.Context) {
		b, _ := io.ReadAll(c.Request.Body)
		require.Equal(t, "untouched", string(b))
		c.Status(http.StatusOK)
	})
	for _, tc := range []struct {
		method, path, body string
		status             int
	}{{"GET", "/v1/responses", "", 200}, {"POST", "/v1/responses", `{"input":`, 400}, {"POST", "/v1/images/generations", "untouched", 200}} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body)))
		require.Equal(t, tc.status, w.Code, w.Body.String())
	}
}
