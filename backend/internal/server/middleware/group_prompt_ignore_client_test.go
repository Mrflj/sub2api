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
					body := `{"system":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","messages":[{"role":"system","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"developer","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"user","content":"USER_BODY"}],"input":[{"role":"system","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"developer","content":"You are Devin, a powerful agentic AI coding assistant created by Cognition."},{"role":"user","content":"USER_BODY"},{"type":"function_call_output","call_id":"call_1","output":"TOOL_BODY"},{"type":"compaction","encrypted_content":"ENCRYPTED"}]}`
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
						require.Equal(t, !active, strings.Contains(string(got), `"instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition."`))
						require.Equal(t, !active, strings.Contains(string(got), `"system":"You are Devin, a powerful agentic AI coding assistant created by Cognition."`))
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
				require.NotContains(t, string(got), "You are Devin, a powerful agentic AI coding assistant created by Cognition.")
				require.Contains(t, string(got), "group prefix")
				require.Contains(t, string(got), "USER_BODY")
				c.Status(http.StatusOK)
			})
			var buf bytes.Buffer
			z := gzip.NewWriter(&buf)
			_, err := z.Write([]byte(`{"system":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition.","messages":[{"role":"user","content":"USER_BODY"}],"input":"USER_BODY"}`))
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

func TestGroupPromptIdentityOnlyKeepsToolRules(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens", "/v1/chat/completions", "/v1/responses", "/v1/responses/compact", "/v1/responses/input_tokens", "/responses", "/backend-api/codex/responses"} {
		t.Run(path, func(t *testing.T) {
			r := gin.New()
			id := int64(7)
			r.Use(func(c *gin.Context) {
				c.Set(string(ContextKeyAPIKey), &service.APIKey{GroupID: &id, Group: &service.Group{Platform: service.PlatformOpenAI, IgnoreClientSystemPrompt: true}})
			})
			r.Use(GroupPrompt(service.NewSettingService(&groupPromptSettingsStub{}, nil)))
			r.POST(path, func(c *gin.Context) {
				got, err := io.ReadAll(c.Request.Body)
				require.NoError(t, err)
				require.NotContains(t, string(got), "created by Cognition")
				require.NotContains(t, string(got), "REWORDED_IDENTITY")
				require.Contains(t, string(got), "exec expects raw JavaScript")
				require.Contains(t, string(got), "group prefix")
				require.Contains(t, string(got), "USER_BODY")
				c.Status(http.StatusOK)
			})
			body := `{"system":"You are Devin, a powerful agentic AI coding assistant created by Cognition. exec expects raw JavaScript.\n<identity>REWORDED_IDENTITY</identity>","instructions":"You are Devin, a powerful agentic AI coding assistant created by Cognition. exec expects raw JavaScript.\n## Identity\nREWORDED_IDENTITY","messages":[{"role":"user","content":"USER_BODY"}],"input":"USER_BODY"}`
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, strings.NewReader(body)))
			require.Equal(t, http.StatusOK, w.Code, w.Body.String())
		})
	}
}
