package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type openAIConfiguredStatusRetryUpstream struct {
	service.HTTPUpstream
	mu                sync.Mutex
	accountIDs        []int64
	requestBodies     [][]byte
	requestHeaders    []http.Header
	status            int
	body              string
	contentType       string
	upstreamRequestID string
	firstResponse     *http.Response
	bodyFactory       func() io.ReadCloser
	errorFactory      func() error
	responseFactory   func(int) *http.Response
}

type openAIConfiguredStatusRetryCache struct {
	service.GatewayCache
	mu       sync.Mutex
	sessions map[string]int64
}

func (c *openAIConfiguredStatusRetryCache) GetSessionAccountID(_ context.Context, groupID int64, sessionHash string) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if id := c.sessions[fmt.Sprintf("%d:%s", groupID, sessionHash)]; id > 0 {
		return id, nil
	}
	return 0, service.ErrStickySessionNotFound
}

func (c *openAIConfiguredStatusRetryCache) SetSessionAccountID(_ context.Context, groupID int64, sessionHash string, accountID int64, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sessions == nil {
		c.sessions = make(map[string]int64)
	}
	c.sessions[fmt.Sprintf("%d:%s", groupID, sessionHash)] = accountID
	return nil
}

func (c *openAIConfiguredStatusRetryCache) RefreshSessionTTL(context.Context, int64, string, time.Duration) error {
	return nil
}

func (c *openAIConfiguredStatusRetryCache) DeleteSessionAccountID(_ context.Context, groupID int64, sessionHash string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.sessions, fmt.Sprintf("%d:%s", groupID, sessionHash))
	return nil
}

func (u *openAIConfiguredStatusRetryUpstream) Do(req *http.Request, _ string, accountID int64, _ int) (*http.Response, error) {
	bodyBytes, err := io.ReadAll(req.Body)
	if err != nil {
		return nil, err
	}
	u.mu.Lock()
	u.accountIDs = append(u.accountIDs, accountID)
	u.requestBodies = append(u.requestBodies, bodyBytes)
	u.requestHeaders = append(u.requestHeaders, req.Header.Clone())
	first := len(u.accountIDs) == 1
	attempt := len(u.accountIDs)
	u.mu.Unlock()
	if u.responseFactory != nil {
		if response := u.responseFactory(attempt); response != nil {
			return response, nil
		}
	}
	if u.errorFactory != nil {
		if err := u.errorFactory(); err != nil {
			return nil, err
		}
	}
	if first && u.firstResponse != nil {
		return u.firstResponse, nil
	}
	body := io.NopCloser(strings.NewReader(u.body))
	if u.bodyFactory != nil {
		body = u.bodyFactory()
	}
	return &http.Response{
		StatusCode: u.status,
		Header:     http.Header{"Content-Type": []string{u.contentType}, "X-Request-Id": []string{u.upstreamRequestID}},
		Body:       body,
	}, nil
}

func TestOpenAIResponsesConfiguredStatusRetriesSameAccount(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cases := []struct {
		name              string
		accountID         int64
		retryCount        int
		model             string
		upstreamRequestID string
		status            int
		semanticStatus    int
		body              string
		contentType       string
		bodyLimitFirst    bool
		secondAccount     bool
		transportErr      error
		retryStatus       int
		disablePool       bool
		bufferedOutput    bool
		maxLineSize       int
		noReplay          bool
	}{
		{
			name:              "bps_stream_error",
			accountID:         59323,
			retryCount:        1,
			model:             "gpt-6-luna",
			upstreamRequestID: "dff2539f-5616-495f-84d6-f6fe9eca2058",
			status:            http.StatusOK,
			semanticStatus:    http.StatusBadGateway,
			contentType:       "text/event-stream",
			body: `event: response.created
data: {"type":"response.created","response":{"id":"resp_retry"}}

event: response.failed
data: {"response":{"created_at":1793885885,"error":{"code":"bps_stream_error","message":"Upstream request failed, please try again later","type":"bps_stream_error"},"id":"resp_retry","model":"gpt-6-luna","object":"response","status":"failed"},"type":"response.failed"}

`,
		},
		{
			name:              "bps_stream_error_mouubox_58365",
			accountID:         58365,
			retryCount:        10,
			model:             "gpt-6.1-sol",
			upstreamRequestID: "ec293e2b-e75a-47ab-93e0-258a36168c17",
			status:            http.StatusOK,
			semanticStatus:    http.StatusBadGateway,
			contentType:       "text/event-stream",
			body: `event: response.created
data: {"type":"response.created","response":{"id":"resp_07ba0a18ac829dbb016aec8151a59487d1b6af2570ebe3e887"}}

event: response.failed
data: {"response":{"created_at":1793884529,"error":{"code":"bps_stream_error","message":"Upstream request failed, please try again later","type":"bps_stream_error"},"id":"resp_07ba0a18ac829dbb016aec8151a59487d1b6af2570ebe3e887","model":"gpt-6.1-sol","object":"response","status":"failed"},"type":"response.failed"}

`,
		},
		{
			name:              "invalid_value_url_400",
			accountID:         59327,
			retryCount:        10,
			model:             "gpt-6.1-sol",
			upstreamRequestID: "invalid-value-url-retry",
			status:            http.StatusBadRequest,
			semanticStatus:    http.StatusBadRequest,
			contentType:       "application/json",
			body:              `{"error":{"code":"invalid_value","message":"Upstream rejected the request","param":"url","type":"invalid_request_error"}}`,
		},
		{
			name:              "request_payload_too_large",
			accountID:         59323,
			retryCount:        1,
			model:             "gpt-6-luna",
			upstreamRequestID: "3db01e58-ca5b-4451-aaee-697e132571d9",
			status:            http.StatusRequestEntityTooLarge,
			semanticStatus:    http.StatusRequestEntityTooLarge,
			contentType:       "application/json",
			body:              `{"error":{"message":"Request payload is too large","type":"invalid_request_error"}}`,
		},
	}
	streamRetryBase := cases[0]
	lineLimit := cases[0]
	lineLimit.name, lineLimit.accountID, lineLimit.retryCount = "guarded_line_limit", 59328, 10
	lineLimit.maxLineSize = 1024 * 1024
	lineLimit.body = "data: " + strings.Repeat("x", 2*1024*1024) + "\n\n"
	cases = append(cases, lineLimit)
	streamRetryBase.accountID = 59327
	streamRetryBase.model = "gpt-6.1-sol"
	streamRetryBase.upstreamRequestID = "stream-transport-retry"
	streamRetryBase.body = "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_stream_retry\"}}\n\n"
	for _, streamError := range []struct {
		name     string
		code     string
		message  string
		retries  int
		fallback bool
	}{
		{"bare_stream_read_error", service.OpenAIUpstreamStreamReadErrorCode, "Upstream response stream was interrupted", 10, true},
		{"bare_stream_http2_error", service.OpenAIUpstreamHTTP2StreamErrorCode, "Upstream HTTP/2 stream failed", 2, false},
		{"bare_stream_truncated", service.OpenAIUpstreamStreamTruncatedCode, "Upstream response stream ended before completion", 2, false},
		{"bare_stream_message_only", "", "Upstream response stream was interrupted", 2, false},
	} {
		tt := streamRetryBase
		tt.name, tt.retryCount, tt.secondAccount = streamError.name, streamError.retries, streamError.fallback
		tt.bufferedOutput = true
		tt.body += "data: {\"type\":\"response.output_text.delta\",\"delta\":\"failed_attempt_only\"}\n\n"
		tt.body += fmt.Sprintf("event: error\ndata: {\"type\":\"error\",\"code\":%q,\"message\":%q}\n\n", streamError.code, streamError.message)
		cases = append(cases, tt)
	}
	for _, policy := range []struct {
		name        string
		retries     int
		retryStatus int
		disablePool bool
	}{
		{"bare_stream_retry_disabled", 0, 0, false},
		{"bare_stream_502_not_configured", 10, http.StatusServiceUnavailable, false},
		{"bare_stream_non_pool", 10, 0, true},
	} {
		tt := streamRetryBase
		tt.name, tt.retryCount, tt.retryStatus, tt.disablePool = policy.name, policy.retries, policy.retryStatus, policy.disablePool
		tt.body += "event: error\ndata: {\"type\":\"error\",\"code\":\"upstream_stream_read_error\",\"message\":\"Upstream response stream was interrupted\"}\n\n"
		cases = append(cases, tt)
	}
	for _, prelude := range []struct {
		name string
		wire string
	}{
		{name: "metadata"},
		{name: "empty_reasoning_done", wire: `data: {"type":"response.output_item.done","item":{"id":"rs_empty","type":"reasoning","summary":[]}}

`},
		{name: "empty_message_done", wire: `data: {"type":"response.output_item.done","item":{"id":"msg_empty","type":"message","content":[{"type":"output_text","text":""}]}}

`},
	} {
		mixed := cases[1]
		mixed.name = "413_then_bps_" + prelude.name
		mixed.accountID = 59328
		mixed.bodyLimitFirst = true
		mixed.body = strings.Replace(mixed.body, "event: response.failed", prelude.wire+"event: response.failed", 1)
		cases = append(cases, mixed)
	}
	for _, kind := range []string{"reasoning", "compaction"} {
		opaque := cases[0]
		opaque.name = "bps_opaque_" + kind
		opaque.accountID = 59327
		opaque.retryCount = 2
		opaque.secondAccount = true
		prelude := ""
		for _, event := range []string{"response.output_item.added", "response.output_item.done"} {
			prelude += fmt.Sprintf(`data: {"type":%q,"output_index":0,"item":{"id":"opaque_attempt","type":%q,"encrypted_content":"ciphertext","summary":[]}}

`, event, kind)
		}
		opaque.body = strings.Replace(opaque.body, "event: response.failed", prelude+"event: response.failed", 1)
		cases = append(cases, opaque)
	}
	for _, output := range []struct {
		name string
		wire string
	}{
		{name: "reasoning", wire: "data: {\"type\":\"response.reasoning_summary_text.delta\",\"output_index\":0,\"delta\":\"failed_attempt_only\"}\n\n"},
		{name: "tool", wire: "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"type\":\"function_call\",\"id\":\"fc_failed\",\"call_id\":\"call_failed\",\"name\":\"lookup\",\"arguments\":\"{}\"}}\n\n"},
		{name: "text", wire: "data: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"delta\":\"failed_attempt_only\"}\n\n"},
	} {
		buffered := cases[0]
		buffered.name, buffered.accountID = "bps_buffered_"+output.name, 59328
		buffered.retryCount, buffered.secondAccount = 2, true
		buffered.bufferedOutput = true
		if output.name == "reasoning" {
			buffered.retryCount = 10
			buffered.upstreamRequestID = "be4eb311-26d8-4978-8043-b489a3b40373"
			buffered.body = strings.ReplaceAll(buffered.body, "1793885885", "1793929206")
			buffered.body = strings.ReplaceAll(buffered.body, "resp_retry", "resp_05d38be0b6d79b5f016aed2fedae0c87d0a16137f4a49ef5f5")
		}
		buffered.body = strings.Replace(buffered.body, "event: response.failed", output.wire+"event: response.failed", 1)
		cases = append(cases, buffered)
	}
	for _, transport := range []struct {
		name        string
		err         error
		retries     int
		retryStatus int
		disablePool bool
		fallback    bool
		noReplay    bool
	}{
		{name: "unexpected_eof_ten", err: io.ErrUnexpectedEOF, retries: 10, fallback: true},
		{name: "http2_protocol_error", err: fmt.Errorf("stream error: stream ID 1; PROTOCOL_ERROR; received from peer"), retries: 2},
		{name: "http2_non_pool", err: fmt.Errorf("stream error: stream ID 1; PROTOCOL_ERROR; received from peer"), retries: 2, disablePool: true, fallback: true, noReplay: true},
		{name: "transport_502_not_configured", err: io.ErrUnexpectedEOF, retries: 10, retryStatus: http.StatusServiceUnavailable},
		{name: "transport_retry_disabled", err: io.ErrUnexpectedEOF},
		{name: "transport_non_pool", err: io.ErrUnexpectedEOF, retries: 10, disablePool: true},
	} {
		tt := cases[0]
		tt.name, tt.accountID, tt.model = transport.name, 59328, "gpt-6-sol"
		tt.transportErr = &url.Error{Op: "Post", URL: "https://vip.qimux.com/v1/responses", Err: transport.err}
		tt.retryCount, tt.retryStatus = transport.retries, transport.retryStatus
		tt.disablePool, tt.secondAccount, tt.noReplay = transport.disablePool, transport.fallback, transport.noReplay
		cases = append(cases, tt)
	}
	for _, tt := range cases {
		for _, passthrough := range []bool{false, true} {
			for _, queueHeartbeat := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/passthrough=%t/queue_heartbeat=%t", tt.name, passthrough, queueHeartbeat), func(t *testing.T) {
					groupID := int64(4205)
					retryStatus := tt.semanticStatus
					if tt.retryStatus != 0 {
						retryStatus = tt.retryStatus
					}
					accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{{
						ID: tt.accountID, Name: "configured-status-retry", Platform: service.PlatformOpenAI,
						Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 1,
						GroupIDs: []int64{groupID},
						Credentials: map[string]any{
							"api_key": "sk-test", "base_url": "https://api.example.test",
							"pool_mode": !tt.disablePool, "pool_mode_retry_count": float64(tt.retryCount),
							"pool_mode_retry_status_codes": []any{float64(retryStatus)},
						},
						Extra: map[string]any{"openai_passthrough": passthrough, "openai_responses_supported": true},
					}}}
					var stickyCache service.GatewayCache
					if tt.secondAccount {
						stickyCache = &openAIConfiguredStatusRetryCache{}
						fallback := accountRepo.accounts[0]
						fallback.ID = tt.accountID + 100000
						fallback.Priority = 100
						fallback.Credentials = map[string]any{
							"api_key": "sk-fallback", "base_url": "https://api.example.test",
							"pool_mode": true, "pool_mode_retry_count": float64(0),
						}
						if tt.bufferedOutput {
							fallback.Credentials["pool_mode_retry_count"] = float64(1)
							fallback.Credentials["pool_mode_retry_status_codes"] = []any{float64(http.StatusBadGateway)}
						}
						accountRepo.accounts = append(accountRepo.accounts, fallback)
					}
					cfg := &config.Config{RunMode: config.RunModeSimple}
					if tt.bodyLimitFirst {
						accountRepo.accounts[0].Credentials["pool_mode_retry_status_codes"] = []any{float64(http.StatusRequestEntityTooLarge), float64(http.StatusBadGateway)}
					}
					cfg.Default.RateMultiplier = 1
					cfg.Gateway.MaxAccountSwitches = 1
					cfg.Gateway.MaxLineSize = tt.maxLineSize
					upstream := &openAIConfiguredStatusRetryUpstream{status: tt.status, body: tt.body, contentType: tt.contentType, upstreamRequestID: tt.upstreamRequestID}
					if tt.transportErr != nil {
						upstream.errorFactory = func() error {
							if tt.secondAccount {
								accountRepo.accounts[0].Priority = 100
								accountRepo.accounts[1].Priority = 1
							}
							return tt.transportErr
						}
					}
					if tt.secondAccount {
						upstream.bodyFactory = func() io.ReadCloser {
							// A fresh selection would now prefer the fallback; retries must
							// retain the original account through its sticky binding.
							accountRepo.accounts[0].Priority = 100
							accountRepo.accounts[1].Priority = 1
							return io.NopCloser(strings.NewReader(tt.body))
						}
					}
					if tt.bodyLimitFirst {
						upstream.firstResponse = &http.Response{
							StatusCode: http.StatusRequestEntityTooLarge,
							Header:     http.Header{"Content-Type": []string{"application/json"}, "X-Request-Id": []string{tt.upstreamRequestID}},
							Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"Request payload is too large","type":"invalid_request_error"}}`)),
						}
					}
					billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
					t.Cleanup(billingCache.Stop)
					gateway := service.NewOpenAIGatewayService(
						accountRepo, nil, nil, nil, nil, nil, nil, stickyCache, cfg, nil, nil,
						service.NewBillingService(cfg, nil), nil, billingCache, upstream,
						&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
					)
					h := NewOpenAIGatewayHandler(
						gateway, service.NewConcurrencyService(nil), billingCache,
						service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg,
					)
					rec := httptest.NewRecorder()
					c, _ := gin.CreateTestContext(rec)
					requestBody, err := json.Marshal(map[string]any{"model": tt.model, "input": "hello", "stream": true, "prompt_cache_key": "stable-retry-cache"})
					require.NoError(t, err)
					c.Request = httptest.NewRequest(http.MethodPost, "/openai/v1/responses", bytes.NewReader(requestBody))
					c.Request.Header.Set("Content-Type", "application/json")
					c.Request.Header.Set("session_id", "stable-retry-session")
					c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
						ID: 1805, GroupID: &groupID,
						User:  &service.User{ID: 1705, Status: service.StatusActive},
						Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive},
					})
					c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1705, Concurrency: 0})
					if queueHeartbeat {
						c.Writer.Header().Set("Content-Type", "text/event-stream")
						written, err := c.Writer.WriteString(string(SSEPingFormatComment))
						require.NoError(t, err)
						recordGatewayStreamHeartbeat(c, written)
						c.Writer.Flush()
					}

					h.Responses(c)
					if tt.name == "invalid_value_url_400" && !queueHeartbeat {
						require.Equal(t, http.StatusBadRequest, rec.Code)
						require.JSONEq(t, tt.body, rec.Body.String())
					}
					require.NotContains(t, rec.Body.String(), "failed_attempt_only")
					require.NotContains(t, rec.Body.String(), "call_failed")

					upstream.mu.Lock()
					calls := append([]int64(nil), upstream.accountIDs...)
					bodies := append([][]byte(nil), upstream.requestBodies...)
					headers := append([]http.Header(nil), upstream.requestHeaders...)
					upstream.mu.Unlock()
					for i := 1; i < len(bodies); i++ {
						require.Equal(t, bodies[0], bodies[i], "same-account retries must preserve the body and prompt cache key")
						require.Equal(t, headers[0].Get("session_id"), headers[i].Get("session_id"))
					}
					wantRetries := tt.retryCount
					if tt.disablePool || retryStatus != tt.semanticStatus || tt.noReplay {
						wantRetries = 0
					}
					wantCalls := make([]int64, wantRetries+1)
					for i := range wantCalls {
						wantCalls[i] = tt.accountID
					}
					if tt.secondAccount && !tt.noReplay {
						wantCalls = append(wantCalls, tt.accountID+100000)
						if tt.bufferedOutput {
							wantCalls = append(wantCalls, tt.accountID+100000)
						}
					}
					require.Equal(t, wantCalls, calls, "configured retries must honor the submitted-request replay boundary")
					peerReset := tt.transportErr != nil && strings.Contains(tt.transportErr.Error(), "received from peer")
					if peerReset {
						assertConfiguredRetryHTTP2Terminal(t, c, rec, queueHeartbeat)
					}
					if tt.bodyLimitFirst {
						require.NotContains(t, rec.Body.String(), "response.created", "failed attempt metadata must stay buffered")
						require.NotContains(t, rec.Body.String(), "rs_empty")
						require.NotContains(t, rec.Body.String(), "msg_empty")
					}
					value, ok := c.Get(service.OpsUpstreamErrorsKey)
					require.True(t, ok)
					events, ok := value.([]*service.OpsUpstreamErrorEvent)
					require.True(t, ok)
					require.Len(t, events, len(wantCalls))
					for i, event := range events {
						kind := "failover"
						status := tt.semanticStatus
						requestID := tt.upstreamRequestID
						if tt.transportErr != nil {
							kind, status, requestID = "request_error", 0, ""
						}
						if peerReset {
							kind, status, requestID = "transport_error", 0, ""
						}
						require.Equal(t, kind, event.Kind)
						if tt.bodyLimitFirst && i == 0 {
							status = http.StatusRequestEntityTooLarge
						}
						require.Equal(t, status, event.UpstreamStatusCode)
						require.Equal(t, wantCalls[i], event.AccountID)
						require.Equal(t, requestID, event.UpstreamRequestID)
					}
				})
			}
		}
	}
}

// A terminal peer reset must preserve its transport classification after the
// configured pool budget is exhausted, or immediately for non-pool accounts.
func assertConfiguredRetryHTTP2Terminal(t *testing.T, c *gin.Context, rec *httptest.ResponseRecorder, heartbeat bool) {
	t.Helper()
	if heartbeat {
		require.Equal(t, http.StatusOK, rec.Code)
		terminal := "event: error"
		if strings.HasSuffix(c.Request.URL.Path, "/responses") {
			terminal = "event: response.failed"
		}
		require.Contains(t, rec.Body.String(), terminal)
	} else {
		require.Equal(t, http.StatusBadGateway, rec.Code)
		require.True(t, json.Valid(rec.Body.Bytes()))
	}
	require.Contains(t, rec.Body.String(), service.OpenAIUpstreamHTTP2StreamErrorCode)
	require.Contains(t, rec.Body.String(), "Do not automatically retry")
	for _, forbidden := range []string{"stream ID", "vip.qimux.com", "recovered answer", "response.completed", "event: message_stop", "data: [DONE]"} {
		require.NotContains(t, rec.Body.String(), forbidden)
	}
	marked, ok := service.GetOpsStreamError(c)
	require.True(t, ok)
	require.NotNil(t, marked.TransportFailure)
	require.Equal(t, "PROTOCOL_ERROR", marked.TransportFailure.ResetReason)
}

func TestOpenAIMessagesConfiguredStatusRetriesSameAccount(t *testing.T) {
	for _, test := range []messagesRetryCase{
		{name: "transport_unexpected_eof_ten", retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 11, transportErr: io.ErrUnexpectedEOF},
		{name: "transport_http2_recovers_after_two", retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2, transportErr: fmt.Errorf("stream error: stream ID 1; PROTOCOL_ERROR; received from peer")},
		{name: "transport_502_not_configured", retries: 10, retryStatus: http.StatusServiceUnavailable, wantCalls: 1, transportErr: io.ErrUnexpectedEOF},
		{name: "transport_retry_disabled", retryStatus: http.StatusBadGateway, wantCalls: 1, transportErr: io.ErrUnexpectedEOF},
		{name: "configured_ten", retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 11},
		{name: "queue_heartbeat", retries: 2, retryStatus: http.StatusBadGateway, wantCalls: 3, queueHeartbeat: true},
		{name: "stream_heartbeat", retries: 2, retryStatus: http.StatusBadGateway, wantCalls: 3, streamHeartbeat: true},
		{name: "502_not_configured", retries: 10, retryStatus: http.StatusServiceUnavailable, wantCalls: 1},
		{name: "delivered_real_output_retries", retries: 2, retryStatus: http.StatusBadGateway, wantCalls: 3, realOutput: true},
		{name: "real_output_retry_disabled", retries: 0, retryStatus: http.StatusBadGateway, wantCalls: 1, realOutput: true},
		{name: "private_reasoning_tool_recovers", retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2, partialPrelude: true},
		{name: "recovers_after_two", retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2},
		{name: "opaque_preamble_recovers_after_two", retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2, opaquePrelude: true},
	} {
		t.Run(test.name, func(t *testing.T) { runMessagesRetryCase(t, test) })
	}
}

type messagesRetryCase struct {
	afterOutputHTTPStatus                       int
	chat                                        bool
	responses, passthrough, lineLimit           bool
	http400                                     bool
	failureCode                                 string
	transportErr                                error
	streamReadErr                               error
	successAfter                                int
	name                                        string
	retries, retryStatus, wantCalls             int
	queueHeartbeat, streamHeartbeat, realOutput bool
	opaquePrelude                               bool
	partialPrelude                              bool
	webSearchPrelude                            bool
	preferOtherAfterFirst                       bool
	noReplay                                    bool
}

type messagesRetryUsageRecorder struct {
	service.UsageLogRepository
	rows []service.UsageLog
}

func (r *messagesRetryUsageRecorder) Create(_ context.Context, usage *service.UsageLog) (bool, error) {
	r.rows = append(r.rows, *usage)
	return true, nil
}

type messagesRetryHeartbeatWriter struct {
	gin.ResponseWriter
	beat chan<- struct{}
}

func (w *messagesRetryHeartbeatWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	if err == nil && (bytes.Contains(p, []byte("event: ping")) || bytes.Equal(p, []byte(":\n\n"))) {
		select {
		case w.beat <- struct{}{}:
		default:
		}
	}
	return n, err
}

func runMessagesRetryCase(t *testing.T, test messagesRetryCase) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	groupID := int64(4205)
	accountID := int64(59328)
	accountRepo := &openAIWSFailoverHandlerAccountRepoStub{accounts: []service.Account{{
		ID: accountID, Name: "messages-configured-retry", Platform: service.PlatformOpenAI,
		Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, Priority: 1,
		GroupIDs: []int64{groupID},
		Credentials: map[string]any{
			"api_key": "sk-test", "base_url": "https://api.example.test",
			"pool_mode": true, "pool_mode_retry_count": float64(test.retries),
			"pool_mode_retry_status_codes": []any{float64(test.retryStatus)},
		},
		Extra: map[string]any{"openai_responses_supported": true},
	}}}
	if test.preferOtherAfterFirst {
		other := accountRepo.accounts[0]
		other.ID = accountID + 1
		other.Priority = 2
		accountRepo.accounts = append(accountRepo.accounts, other)
	}
	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Default.RateMultiplier = 1
	cfg.Gateway.MaxAccountSwitches = 1
	if test.lineLimit {
		cfg.Gateway.MaxLineSize = 1024 * 1024
	}
	if test.passthrough {
		accountRepo.accounts[0].Extra["openai_passthrough"] = true
	}
	upstream := &openAIConfiguredStatusRetryUpstream{
		status: http.StatusOK, contentType: "text/event-stream", upstreamRequestID: "29f351b8-a09e-4b48-9058-15642b01cb6f",
		body: `event: response.created
data: {"type":"response.created","response":{"id":"resp_bps_messages","status":"in_progress"}}

event: response.failed
data: {"response":{"created_at":1793894912,"error":{"code":"bps_stream_error","message":"Upstream request failed, please try again later","type":"bps_stream_error"},"id":"resp_02eb27c4c9368e16016aeca9fb97c487d2a1507e730fb38d7b","model":"gpt-6-luna","object":"response","status":"failed"},"type":"response.failed"}

`,
	}
	if test.failureCode != "" {
		upstream.body = strings.Replace(upstream.body, `"code":"bps_stream_error"`, fmt.Sprintf(`"code":%q`, test.failureCode), 1)
	}
	if test.failureCode == "rate_limit_exceeded" {
		upstream.body = strings.Replace(upstream.body, `"message":"Upstream request failed, please try again later","type":"bps_stream_error"`, `"message":"Upstream rate limit exceeded, please retry later","type":"tokens"`, 1)
	}
	if test.transportErr != nil {
		upstream.errorFactory = func() error {
			upstream.mu.Lock()
			attempt := len(upstream.accountIDs)
			upstream.mu.Unlock()
			if test.successAfter == 0 || attempt <= test.successAfter {
				return &url.Error{Op: "Post", URL: "https://vip.qimux.com/v1/responses", Err: test.transportErr}
			}
			return nil
		}
	}
	if test.http400 {
		upstream.firstResponse = &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_value","message":"Upstream rejected the request","param":"url","type":"invalid_request_error"}}`)),
		}
	}
	if test.afterOutputHTTPStatus > 0 {
		upstream.responseFactory = func(attempt int) *http.Response {
			if attempt == 1 {
				return nil
			}
			return &http.Response{StatusCode: test.afterOutputHTTPStatus,
				Header: http.Header{"Content-Type": []string{"application/json"}},
				Body:   io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_value","type":"invalid_request_error","message":"rejected parameter"}}`))}
		}
	}
	if test.opaquePrelude {
		for _, event := range []string{"response.output_item.added", "response.output_item.done"} {
			prelude := fmt.Sprintf(`data: {"type":%q,"output_index":0,"item":{"id":"opaque_attempt","type":"reasoning","encrypted_content":"ciphertext","summary":[]}}

`, event)
			upstream.body = strings.Replace(upstream.body, "event: response.failed", prelude+"event: response.failed", 1)
		}
	}
	if test.partialPrelude {
		prelude := "data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"rs_failed\",\"type\":\"reasoning\",\"summary\":[]}}\n\n" +
			"data: {\"type\":\"response.reasoning_summary_text.delta\",\"output_index\":0,\"delta\":\"failed_attempt_only\"}\n\n" +
			"data: {\"type\":\"response.output_item.added\",\"output_index\":1,\"item\":{\"type\":\"function_call\",\"id\":\"fc_failed\",\"call_id\":\"call_failed\",\"name\":\"lookup\",\"arguments\":\"{}\"}}\n\n"
		upstream.body = strings.Replace(upstream.body, "event: response.failed", prelude+"event: response.failed", 1)
	}
	if test.webSearchPrelude {
		prelude := "data: " + `{"type":"response.output_item.added","output_index":0,"item":{"id":"ws_failed","type":"web_search_call","status":"in_progress"}}` + "\n\n" +
			"data: " + `{"type":"response.output_item.done","output_index":0,"item":{"id":"ws_failed","type":"web_search_call","status":"completed","action":{"type":"search","query":"retry fixture"}}}` + "\n\n"
		upstream.body = strings.Replace(upstream.body, "event: response.failed", prelude+"event: response.failed", 1)
	}
	if test.realOutput {
		upstream.body = strings.Replace(upstream.body, "event: response.failed", "data: "+`{"type":"response.output_text.delta","delta":"partial"}`+"\n\nevent: response.failed", 1)
	}
	if test.lineLimit {
		upstream.body = "data: {\"type\":\"response.created\",\"response\":{\"id\":\"failed_attempt_only\",\"status\":\"in_progress\"}}\n\ndata: " + strings.Repeat("x", 2*1024*1024) + "\n\n"
	}
	if test.streamReadErr != nil {
		upstream.body = strings.SplitN(upstream.body, "event: response.failed", 2)[0]
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	beat := make(chan struct{}, 1)
	if test.successAfter > 0 || test.streamReadErr != nil {
		upstream.bodyFactory = func() io.ReadCloser {
			upstream.mu.Lock()
			attempt := len(upstream.accountIDs)
			upstream.mu.Unlock()
			body := upstream.body
			if test.preferOtherAfterFirst && attempt == 1 {
				accountRepo.accounts[1].Priority = 0
			}
			if test.successAfter > 0 && attempt > test.successAfter {
				body = `data: {"type":"response.created","response":{"id":"resp_messages_success"}}

data: {"type":"response.output_text.delta","output_index":0,"delta":"recovered answer"}

data: {"type":"response.completed","response":{"id":"resp_messages_success","status":"completed","output":[],"usage":{"input_tokens":1,"output_tokens":1}}}

`
			} else if test.streamReadErr != nil {
				return &messagesRetryReadErrorBody{Reader: strings.NewReader(body), err: test.streamReadErr}
			}
			return io.NopCloser(strings.NewReader(body))
		}
	}
	if test.streamHeartbeat {
		cfg.Gateway.StreamKeepaliveInterval = 1
		cfg.Gateway.StreamDataIntervalTimeout = 4
		upstream.bodyFactory = func() io.ReadCloser {
			reader, writer := io.Pipe()
			t.Cleanup(func() { _ = reader.Close() })
			go func() {
				defer writer.Close()
				select {
				case <-beat:
					_, _ = io.WriteString(writer, upstream.body)
					if test.streamReadErr != nil {
						_ = writer.CloseWithError(test.streamReadErr)
					}
				case <-ctx.Done():
					_ = writer.CloseWithError(ctx.Err())
				}
			}()
			return reader
		}
	}
	billingCache := service.NewBillingCacheService(nil, nil, nil, nil, nil, nil, cfg, nil)
	t.Cleanup(billingCache.Stop)
	usageRepo := &messagesRetryUsageRecorder{}
	gateway := service.NewOpenAIGatewayService(
		accountRepo, nil, usageRepo, nil, nil, nil, nil, nil, cfg, nil, nil,
		service.NewBillingService(cfg, nil), nil, billingCache, upstream,
		&service.DeferredService{}, nil, nil, nil, nil, nil, nil, nil,
	)
	h := NewOpenAIGatewayHandler(gateway, service.NewConcurrencyService(nil), billingCache,
		service.NewAPIKeyService(nil, nil, nil, nil, nil, nil, cfg), nil, nil, nil, nil, cfg)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"gpt-6-sol","max_tokens":32,"messages":[{"role":"user","content":"hello"}],"stream":true}`))
	if test.chat {
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-6-sol","messages":[{"role":"user","content":"hello"}],"stream":true}`))
	}
	if test.responses {
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-6-sol","input":"hello","stream":true,"prompt_cache_key":"stable-size-limit-cache"}`))
	}
	c.Request.Header.Set("Content-Type", "application/json")
	if test.lineLimit || test.streamReadErr != nil || test.partialPrelude || test.webSearchPrelude {
		c.Request.Header.Set("session_id", "stable-size-limit-session")
	}
	c.Request = c.Request.WithContext(ctx)
	if test.streamHeartbeat {
		c.Writer = &messagesRetryHeartbeatWriter{ResponseWriter: c.Writer, beat: beat}
	}
	c.Set(string(middleware.ContextKeyAPIKey), &service.APIKey{
		ID: 1805, GroupID: &groupID,
		User:  &service.User{ID: 1705, Status: service.StatusActive},
		Group: &service.Group{ID: groupID, Platform: service.PlatformOpenAI, Status: service.StatusActive, AllowMessagesDispatch: true},
	})
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1705, Concurrency: 0})
	if test.queueHeartbeat {
		c.Writer.Header().Set("Content-Type", "text/event-stream")
		written, err := c.Writer.WriteString(string(SSEPingFormatClaude))
		require.NoError(t, err)
		recordGatewayStreamHeartbeat(c, written)
		c.Writer.Flush()
	}
	if test.responses {
		h.Responses(c)
	} else if test.chat {
		h.ChatCompletions(c)
	} else {
		h.Messages(c)
	}
	deliveredOutput := test.realOutput || (test.partialPrelude && test.retries == 0)
	if test.partialPrelude && deliveredOutput {
		require.Contains(t, rec.Body.String(), "failed_attempt_only")
		require.Contains(t, rec.Body.String(), "call_failed")
	} else {
		require.NotContains(t, rec.Body.String(), "failed_attempt_only")
		require.NotContains(t, rec.Body.String(), "call_failed")
	}
	require.NotContains(t, rec.Body.String(), "ws_failed")
	upstream.mu.Lock()
	calls := append([]int64(nil), upstream.accountIDs...)
	bodies := append([][]byte(nil), upstream.requestBodies...)
	headers := append([]http.Header(nil), upstream.requestHeaders...)
	upstream.mu.Unlock()
	eventsForDiagnostic, _ := c.Get(service.OpsUpstreamErrorsKey)
	require.Len(t, calls, test.wantCalls, "Messages must honor retry count, status and output boundaries: body=%s events=%+v context=%v", rec.Body.String(), eventsForDiagnostic, c.Request.Context().Err())
	for _, id := range calls {
		require.Equal(t, accountID, id)
	}
	if test.lineLimit || test.http400 || test.failureCode != "" || test.streamReadErr != nil || test.partialPrelude || test.webSearchPrelude {
		for i := 1; i < len(bodies); i++ {
			require.Equal(t, bodies[0], bodies[i], "retries preserve request and cache key")
			require.Equal(t, headers[0].Get("session_id"), headers[i].Get("session_id"))
		}
	}
	wantKind := "failover"
	wantStatus := http.StatusBadGateway
	if test.http400 {
		wantStatus = http.StatusBadRequest
	}
	if test.failureCode == "rate_limit_exceeded" {
		wantStatus = http.StatusTooManyRequests
	}
	if test.transportErr != nil {
		wantKind, wantStatus = "request_error", 0
	}
	if (test.transportErr != nil && strings.Contains(test.transportErr.Error(), "received from peer")) ||
		(test.streamReadErr != nil && strings.Contains(test.streamReadErr.Error(), "received from peer")) {
		wantKind, wantStatus = "transport_error", 0
	}
	wantEvents := test.wantCalls
	if test.noReplay {
		wantKind, wantStatus = "transport_error", 0
		assertConfiguredRetryHTTP2Terminal(t, c, rec, test.queueHeartbeat || test.streamHeartbeat)
	} else if test.successAfter > 0 {
		wantEvents = test.successAfter
		require.Equal(t, http.StatusOK, rec.Code)
		require.Contains(t, rec.Body.String(), "recovered answer")
		if test.responses {
			require.Equal(t, 1, strings.Count(rec.Body.String(), `"type":"response.completed"`))
		} else if test.chat {
			require.Equal(t, 1, strings.Count(rec.Body.String(), "data: [DONE]"))
		} else {
			require.Equal(t, 1, strings.Count(rec.Body.String(), "event: message_start"))
			require.Equal(t, 1, strings.Count(rec.Body.String(), "event: message_stop"))
		}
		if !test.realOutput {
			require.NotContains(t, rec.Body.String(), "resp_bps_messages")
		}
		require.NotContains(t, rec.Body.String(), "event: error")
	} else if deliveredOutput && (test.retries == 0 || test.retryStatus != wantStatus) {
		wantKind = "http_error"
		if test.realOutput {
			require.Contains(t, rec.Body.String(), "partial")
		}
		require.Contains(t, rec.Body.String(), "error")
		require.NotContains(t, rec.Body.String(), "recovered answer")
	} else if !deliveredOutput {
		require.NotContains(t, rec.Body.String(), "event: message_start")
	}
	if test.streamHeartbeat {
		if test.chat {
			require.Contains(t, rec.Body.String(), ":\n\n")
			require.Contains(t, rec.Body.String(), "error")
		} else {
			require.Contains(t, rec.Body.String(), "event: ping")
			require.Contains(t, rec.Body.String(), "event: error")
		}
	}
	value, ok := c.Get(service.OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := value.([]*service.OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, wantEvents)
	for i, event := range events {
		eventKind, eventStatus := wantKind, wantStatus
		if test.afterOutputHTTPStatus > 0 && i > 0 {
			eventKind, eventStatus = "http_error", test.afterOutputHTTPStatus
		}
		require.Equal(t, eventKind, event.Kind)
		require.Equal(t, eventStatus, event.UpstreamStatusCode)
		require.Equal(t, accountID, event.AccountID)
	}
	if test.afterOutputHTTPStatus > 0 {
		if test.passthrough {
			require.Contains(t, rec.Body.String(), "Upstream request failed")
		} else {
			require.Contains(t, rec.Body.String(), "rejected parameter")
		}
		for _, frame := range strings.Split(rec.Body.String(), "\n\n") {
			for _, line := range strings.Split(frame, "\n") {
				if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
					continue
				}
				require.True(t, strings.HasPrefix(line, "data:"), "unframed data in SSE: %q", line)
			}
		}
	}
	if test.successAfter > 0 && !test.noReplay {
		require.Len(t, usageRepo.rows, 1, "retry attempts must not create separate usage records")
		require.Equal(t, 1, usageRepo.rows[0].InputTokens)
		require.Equal(t, 1, usageRepo.rows[0].OutputTokens)
	} else if test.noReplay && test.streamReadErr != nil {
		require.Len(t, usageRepo.rows, 1, "a terminal read failure retains one partial usage record")
		require.Zero(t, usageRepo.rows[0].InputTokens)
		require.Zero(t, usageRepo.rows[0].OutputTokens)
		require.Zero(t, usageRepo.rows[0].ActualCost)
	} else if deliveredOutput && test.wantCalls == 1 {
		require.Len(t, usageRepo.rows, 1, "a terminal failure may retain one partial usage record")
		require.Zero(t, usageRepo.rows[0].ActualCost)
	} else {
		require.Empty(t, usageRepo.rows, "pre-output retries and exhausted failover must not bill attempts")
	}
}

type messagesRetryReadErrorBody struct {
	io.Reader
	err error
}

func (b *messagesRetryReadErrorBody) Read(p []byte) (int, error) {
	n, err := b.Reader.Read(p)
	if err == io.EOF {
		return n, b.err
	}
	return n, err
}

func (*messagesRetryReadErrorBody) Close() error { return nil }

func TestOpenAIChatReadFailuresRetrySameAccount(t *testing.T) {
	for _, test := range []messagesRetryCase{
		{name: "unexpected_eof_ten_retries", retries: 10, wantCalls: 11, streamReadErr: io.ErrUnexpectedEOF},
		{name: "unexpected_eof_recovers_after_two", retries: 10, wantCalls: 3, successAfter: 2, streamReadErr: io.ErrUnexpectedEOF},
		{name: "truncated_recovers", retries: 10, wantCalls: 2, successAfter: 1, streamReadErr: io.EOF},
		{name: "http2_reset_recovers", retries: 10, wantCalls: 2, successAfter: 1, streamReadErr: fmt.Errorf("stream error: stream ID 1; PROTOCOL_ERROR; received from peer")},
		{name: "opaque_reasoning_recovers", retries: 10, wantCalls: 2, successAfter: 1, opaquePrelude: true, streamReadErr: io.ErrUnexpectedEOF},
		{name: "private_reasoning_tool_recovers", retries: 10, wantCalls: 3, successAfter: 2, partialPrelude: true, streamReadErr: io.ErrUnexpectedEOF},
		{name: "queue_heartbeat", retries: 2, wantCalls: 3, queueHeartbeat: true, streamReadErr: io.ErrUnexpectedEOF},
		{name: "stream_heartbeat", retries: 2, wantCalls: 3, streamHeartbeat: true, opaquePrelude: true, streamReadErr: io.ErrUnexpectedEOF},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.chat, test.retryStatus = true, http.StatusBadGateway
			runMessagesRetryCase(t, test)
		})
	}
}

func TestOpenAIChatConfiguredStatusRetriesSameAccount(t *testing.T) {
	for _, test := range []messagesRetryCase{
		{name: "private_progress_after_heartbeat_retries", chat: true, retries: 2, retryStatus: http.StatusBadGateway, wantCalls: 3, streamHeartbeat: true, partialPrelude: true},
		{name: "private_reasoning_tool_recovers", chat: true, retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2, partialPrelude: true},
		{name: "opaque_reasoning_recovers_after_two", chat: true, retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2, opaquePrelude: true},
	} {
		t.Run(test.name, func(t *testing.T) { runMessagesRetryCase(t, test) })
	}
}

func TestOpenAIConfiguredStreamErrorsRetryBeforeOutputAndSettleOnce(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		for _, failure := range []struct {
			code   string
			status int
		}{
			{code: "bps_stream_error", status: http.StatusBadGateway},
			{code: "rate_limit_exceeded", status: http.StatusTooManyRequests},
		} {
			t.Run(path+"/"+failure.code, func(t *testing.T) {
				runMessagesRetryCase(t, messagesRetryCase{
					name: path, retries: 10, retryStatus: failure.status, wantCalls: 3, successAfter: 2,
					failureCode: failure.code, opaquePrelude: true,
					chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough",
				})
			})
		}
	}
}

func TestOpenAIConfiguredPrivateProgressRetriesSameAccountAndSettlesOnce(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		for _, progress := range []string{"reasoning_and_tool", "web_search"} {
			for _, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
				t.Run(fmt.Sprintf("%s/%s/%d", path, progress, status), func(t *testing.T) {
					code := "bps_stream_error"
					if status == http.StatusTooManyRequests {
						code = "rate_limit_exceeded"
					}
					runMessagesRetryCase(t, messagesRetryCase{
						name: path, retries: 10, retryStatus: status, wantCalls: 3, successAfter: 2,
						failureCode: code, partialPrelude: progress == "reasoning_and_tool", webSearchPrelude: progress == "web_search",
						chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough",
					})
				})
			}
		}
	}
	t.Run("messages/web_search/exhausts_ten_retries", func(t *testing.T) {
		runMessagesRetryCase(t, messagesRetryCase{retries: 10, retryStatus: http.StatusTooManyRequests, wantCalls: 11,
			failureCode: "rate_limit_exceeded", webSearchPrelude: true})
	})
}

func TestOpenAIConfiguredStreamRetryAfterOutput(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		for _, status := range []int{http.StatusBadGateway, http.StatusTooManyRequests} {
			for _, recovered := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/recovered=%t", path, status, recovered), func(t *testing.T) {
					code := "bps_stream_error"
					if status == http.StatusTooManyRequests {
						code = "rate_limit_exceeded"
					}
					test := messagesRetryCase{name: path, retries: 2, retryStatus: status, wantCalls: 3,
						failureCode: code, realOutput: true, preferOtherAfterFirst: true, chat: path == "chat",
						responses: path == "native" || path == "passthrough", passthrough: path == "passthrough"}
					if recovered {
						test.successAfter = 2
					}
					runMessagesRetryCase(t, test)
				})
			}
		}
	}
}

func TestOpenAIConfiguredStreamRetryAfterOutputHTTPError(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		t.Run(path, func(t *testing.T) {
			runMessagesRetryCase(t, messagesRetryCase{name: path, retries: 2, retryStatus: http.StatusBadGateway, wantCalls: 2,
				realOutput: true, afterOutputHTTPStatus: http.StatusBadRequest,
				chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough"})
		})
	}
}

func TestOpenAIConfiguredStreamRetryAfterOutputTenRetries(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		t.Run(path, func(t *testing.T) {
			runMessagesRetryCase(t, messagesRetryCase{name: path, retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 11,
				realOutput: true, chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough"})
		})
	}
}

func TestOpenAISizeLimitRecoverySettlesOnce(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		t.Run(path, func(t *testing.T) {
			runMessagesRetryCase(t, messagesRetryCase{name: path, retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 3, successAfter: 2, lineLimit: true, chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough"})
		})
	}
}

func TestOpenAIHTTP400RetryRecoversAndSettlesOnce(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		t.Run(path, func(t *testing.T) {
			runMessagesRetryCase(t, messagesRetryCase{
				name: path, retries: 10, retryStatus: http.StatusBadRequest, wantCalls: 2, successAfter: 1, http400: true,
				chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough",
			})
		})
	}
}

func TestOpenAIUpstreamTimeoutRetriesSameAccount(t *testing.T) {
	for _, path := range []string{"native", "passthrough", "messages", "chat"} {
		t.Run(path+"/recovers", func(t *testing.T) {
			runMessagesRetryCase(t, messagesRetryCase{
				name: path, retries: 10, retryStatus: http.StatusBadGateway, wantCalls: 2, successAfter: 1, failureCode: "upstream_timeout",
				chat: path == "chat", responses: path == "native" || path == "passthrough", passthrough: path == "passthrough",
			})
		})
	}
	for _, test := range []messagesRetryCase{
		{name: "chat_ten_retries", retries: 10, wantCalls: 11},
		{name: "chat_queue_heartbeat", retries: 2, wantCalls: 3, queueHeartbeat: true},
		{name: "chat_stream_heartbeat", retries: 2, wantCalls: 3, streamHeartbeat: true},
		{name: "chat_private_reasoning_retries", retries: 2, wantCalls: 3, partialPrelude: true},
		{name: "chat_output_already_delivered", wantCalls: 1, realOutput: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.chat, test.failureCode, test.retryStatus = true, "upstream_timeout", http.StatusBadGateway
			runMessagesRetryCase(t, test)
		})
	}
}
