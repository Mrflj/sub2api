//go:build unit

package handler

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

const agentHTTP429Body = `{"error":{"message":"Upstream rate limit exceeded, please retry later","type":"rate_limit_error"}}`
const agentSSE429Body = `{"response":{"error":{"code":"rate_limit_exceeded","message":"Upstream rate limit exceeded, please retry later","type":"tokens"},"id":"resp_failed_attempt","status":"failed"},"sequence_number":10,"type":"response.failed"}`

type agentHTTP429Upstream struct {
	*openAIHTTP524DiagnosticUpstream
	payload  string
	sseEvent string
	preamble string
}

func (u *agentHTTP429Upstream) Do(req *http.Request, proxy string, accountID int64, concurrency int) (*http.Response, error) {
	resp, err := u.openAIHTTP524DiagnosticUpstream.Do(req, proxy, accountID, concurrency)
	if err != nil || resp.StatusCode != http.StatusTooManyRequests {
		return resp, err
	}
	_ = resp.Body.Close()
	payload := u.payload
	if payload == "" {
		payload = agentHTTP429Body
	}
	resp.Header.Set("Content-Type", "application/json")
	resp.Header.Set("Retry-After-Ms", "1")
	if u.sseEvent != "" {
		resp.StatusCode = http.StatusOK
		resp.Header.Set("Content-Type", "text/event-stream")
		payload = u.preamble + "event: " + u.sseEvent + "\ndata: " + payload + "\n\n"
	}
	resp.Body = io.NopCloser(strings.NewReader(payload))
	return resp, nil
}

func TestOpenAIAgentPreservedHistoryHTTP429Retry(t *testing.T) {
	for _, stream := range []bool{false, true} {
		for _, toolResult := range []bool{false, true} {
			for _, known := range []bool{false, true} {
				for _, recover := range []bool{false, true} {
					t.Run(fmt.Sprintf("stream=%t/tool=%t/known=%t/recover=%t", stream, toolResult, known, recover), func(t *testing.T) {
						retryCount := 2
						if stream && toolResult && known {
							retryCount = 10
						}
						accounts := issue715Accounts()
						accounts[1].Schedulable = false
						accounts[0].Type = service.AccountTypeAPIKey
						accounts[0].Concurrency = 0
						accounts[0].Credentials = map[string]any{
							"api_key": "fixture-429-key", "base_url": "https://api.example.test",
							"pool_mode": true, "pool_mode_retry_count": retryCount,
							"pool_mode_retry_status_codes": []any{float64(429)},
						}
						upstream := &agentHTTP429Upstream{openAIHTTP524DiagnosticUpstream: &openAIHTTP524DiagnosticUpstream{
							issue715Upstream: &issue715Upstream{}, failureStatus: 429,
						}}
						h := newOpenAIResponsesFailoverTestHandler(t, upstream, accounts...)
						if known {
							status, answer := issue715Request(t, h, issue715Body(false, true), 99, "fixture-429-thread", false)
							require.Equal(t, http.StatusOK, status, answer)
						}
						h.cfg.Gateway.DisableEncryptedAgentOwnerBinding = true
						mappedStatus, mappedMessage := http.StatusServiceUnavailable, "Selected model is at capacity. Please try a different model."
						h.errorPassthroughService = service.NewErrorPassthroughService(&configuredHTTPPassthroughRepo{rules: []*model.ErrorPassthroughRule{{
							ID: 5, Enabled: true, Keywords: []string{"Please retry later"}, MatchMode: model.MatchModeAny,
							ResponseCode: &mappedStatus, CustomMessage: &mappedMessage,
						}}}, nil)
						upstream.mode = "pool_failure"
						start := len(upstream.ids)
						if recover {
							upstream.recoverAfter = retryCount
						}
						// Make another account preferable after the first rejection.
						upstream.afterFailure = func(int) {
							accounts[1].Schedulable = true
							accounts[0].Priority, accounts[1].Priority = 100, 0
						}
						c, rec := newIssue715Context(t, issue715Body(toolResult, stream))
						service.BindErrorPassthroughService(c, h.errorPassthroughService)
						c.Request.Header.Set("session_id", "fixture-429-thread")
						key, _ := c.Get(string(middleware.ContextKeyAPIKey))
						key.(*service.APIKey).ID = 99
						core, logs := observer.New(zap.DebugLevel)
						c.Request = c.Request.WithContext(logger.IntoContext(c.Request.Context(), zap.New(core)))
						h.Responses(c)

						require.True(t, service.OpenAIAgentRecoveryPreservesHistory(c.Request.Context()))
						require.Len(t, upstream.ids[start:], retryCount+1, rec.Body.String())
						require.Equal(t, retryCount, logs.FilterMessage("openai.pool_mode_same_account_retry").Len())
						require.Zero(t, logs.FilterMessage("openai.upstream_failover_switching").Len())
						for i, id := range upstream.ids[start:] {
							require.EqualValues(t, 1, id)
							require.Equal(t, upstream.bodies[start], upstream.bodies[start+i], "the entire wire body must remain identical")
							require.Equal(t, upstream.requestHeaders[start], upstream.requestHeaders[start+i])
						}
						if recover {
							require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
							require.NotContains(t, rec.Body.String(), "rate limit")
						} else {
							require.Equal(t, mappedStatus, rec.Code, rec.Body.String())
							require.Contains(t, rec.Body.String(), mappedMessage)
						}
					})
				}
			}
		}
	}
}

func TestOpenAIAgentPreservedHistoryHTTP429Stops(t *testing.T) {
	for _, stop := range []string{"retry_disabled", "status_excluded", "non_pool", "cancel", "output", "credentials", "route", "model", "disabled", "sse", "quota", "blocked"} {
		t.Run(stop, func(t *testing.T) {
			accounts := issue715Accounts()
			accounts[1].Schedulable = false
			accounts[0].Type = service.AccountTypeAPIKey
			accounts[0].Concurrency = 0
			accounts[0].Credentials = map[string]any{
				"api_key": "fixture-429-key", "base_url": "https://api.example.test",
				"pool_mode": true, "pool_mode_retry_count": 2,
				"pool_mode_retry_status_codes": []any{float64(429)},
			}
			switch stop {
			case "retry_disabled":
				accounts[0].Credentials["pool_mode_retry_count"] = 0
			case "status_excluded":
				accounts[0].Credentials["pool_mode_retry_status_codes"] = []any{float64(524)}
			case "non_pool":
				accounts[0].Credentials["pool_mode"] = false
			}
			upstream := &agentHTTP429Upstream{openAIHTTP524DiagnosticUpstream: &openAIHTTP524DiagnosticUpstream{
				issue715Upstream: &issue715Upstream{mode: "pool_failure"}, failureStatus: 429,
			}}
			if stop == "sse" {
				upstream.sseEvent = "error"
			}
			if stop == "quota" {
				upstream.payload = `{"error":{"code":"insufficient_quota","type":"insufficient_quota","message":"Quota exceeded"}}`
			}
			if stop == "blocked" {
				upstream.payload = `{"error":{"code":"session_blocked_by_cyber_policy","message":"Session blocked"}}`
			}
			h := newOpenAIResponsesFailoverTestHandler(t, upstream, accounts...)
			h.cfg.Gateway.DisableEncryptedAgentOwnerBinding = true
			c, rec := newIssue715Context(t, issue715Body(false, true))
			c.Request.Header.Set("session_id", "fixture-429-stop")
			ctx, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(ctx)
			upstream.afterFailure = func(int) {
				accounts[1].Schedulable = true
				switch stop {
				case "cancel":
					cancel()
				case "output":
					_, _ = c.Writer.WriteString("data: {\"type\":\"response.output_text.delta\",\"delta\":\"visible\"}\n\n")
					c.Writer.Flush()
				case "credentials":
					accounts[0].Credentials["api_key"] = "fixture-rotated-key"
				case "route":
					accounts[0].Credentials["base_url"] = "https://changed.example.test"
				case "model":
					accounts[0].Credentials["model_mapping"] = map[string]any{"gpt-5.1": "changed-model"}
				case "disabled":
					accounts[0].Schedulable = false
				}
			}
			h.Responses(c)
			if stop == "quota" {
				// The upstream now permits a full-history request rejected before
				// execution to use the ordinary account failover budget.
				require.Equal(t, []int64{1, 2}, upstream.ids, rec.Body.String())
				return
			}
			require.Len(t, upstream.ids, 1, rec.Body.String())
			require.EqualValues(t, 1, upstream.ids[0])
		})
	}
}

func TestOpenAIAgentPreservedHistorySSE429Retry(t *testing.T) {
	const reasoning = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_failed_attempt\",\"output\":[]}}\n\n" +
		"data: {\"type\":\"response.reasoning_summary_text.delta\",\"delta\":\"private progress\"}\n\n"
	const output = "data: {\"type\":\"response.output_text.delta\",\"delta\":\"visible\"}\n\n"
	const tool = "data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"mcp_call\",\"id\":\"fixture_tool\"}}\n\n"
	for _, scenario := range []struct {
		name, preamble, payload string
		attempts, recoverAfter  int
	}{
		{"recovers", reasoning, agentSSE429Body, 2, 1},
		{"exhausted", "", agentSSE429Body, 3, 0},
		{"visible_output", output, agentSSE429Body, 1, 0},
		{"upstream_tool_progress", tool, agentSSE429Body, 1, 0},
		{"quota", "", strings.Replace(agentSSE429Body, `"type":"tokens"`, `"type":"tokens","resets_at":2000000000`, 1), 1, 0},
		{"unknown_code", "", strings.Replace(agentSSE429Body, `"rate_limit_exceeded"`, `"unrecognized_rejection"`, 1), 1, 0},
		{"policy", "", strings.Replace(agentSSE429Body, `"rate_limit_exceeded"`, `"session_blocked_by_cyber_policy"`, 1), 1, 0},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			accounts := issue715Accounts()
			accounts[1].Schedulable = false
			accounts[0].Type = service.AccountTypeAPIKey
			accounts[0].Credentials = map[string]any{
				"api_key": "fixture-sse-429-key", "base_url": "https://api.example.test",
				"pool_mode": true, "pool_mode_retry_count": 2,
				"pool_mode_retry_status_codes": []any{float64(429)},
			}
			upstream := &agentHTTP429Upstream{
				openAIHTTP524DiagnosticUpstream: &openAIHTTP524DiagnosticUpstream{
					issue715Upstream: &issue715Upstream{mode: "pool_failure"}, failureStatus: 429, recoverAfter: scenario.recoverAfter,
				},
				sseEvent: "response.failed", payload: scenario.payload, preamble: scenario.preamble,
			}
			upstream.afterFailure = func(int) {
				accounts[1].Schedulable = true
				accounts[0].Priority, accounts[1].Priority = 100, 0
			}
			h := newOpenAIResponsesFailoverTestHandler(t, upstream, accounts...)
			h.cfg.Gateway.DisableEncryptedAgentOwnerBinding = true
			c, rec := newIssue715Context(t, issue715Body(true, true))
			c.Request.Header.Set("session_id", "fixture-sse-429")
			core, logs := observer.New(zap.DebugLevel)
			c.Request = c.Request.WithContext(logger.IntoContext(c.Request.Context(), zap.New(core)))
			h.Responses(c)
			require.True(t, service.OpenAIAgentRecoveryPreservesHistory(c.Request.Context()))
			require.Len(t, upstream.ids, scenario.attempts, rec.Body.String())
			require.Equal(t, scenario.attempts-1, logs.FilterMessage("openai.pool_mode_same_account_retry").Len())
			require.Zero(t, logs.FilterMessage("openai.upstream_failover_switching").Len())
			for i, id := range upstream.ids {
				require.EqualValues(t, 1, id)
				require.Equal(t, upstream.bodies[0], upstream.bodies[i])
				require.Equal(t, upstream.requestHeaders[0], upstream.requestHeaders[i])
			}
			if scenario.recoverAfter > 0 {
				require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
				require.NotContains(t, rec.Body.String(), "resp_failed_attempt")
				require.NotContains(t, rec.Body.String(), "private progress")
				require.NotContains(t, rec.Body.String(), "rate limit exceeded")
			}
		})
	}
}
