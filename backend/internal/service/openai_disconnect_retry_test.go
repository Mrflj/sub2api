//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestDetachedProxyRetryDisconnect(t *testing.T) {
	for _, mode := range []string{"direct", "backup_with_lease", "rewind"} {
		t.Run(mode, func(t *testing.T) {
			svc, account, _ := runtimeChainFixture(false)
			client, disconnect := context.WithCancel(context.Background())
			defer disconnect()
			if mode == "backup_with_lease" {
				var release context.CancelFunc
				client, release = WithAPIKeyAdmissionOwner(client)
				defer release()
			} else {
				account.Proxy.FallbackMode = FallbackModeDirect
			}
			detached, release := detachUpstreamContext(client)
			defer release()
			req, err := http.NewRequestWithContext(detached, http.MethodPost, "https://example.invalid/v1/responses", strings.NewReader("post"))
			require.NoError(t, err)
			rewind := &passthroughCloseTrackingReadCloser{Reader: strings.NewReader("post")}
			if mode == "rewind" {
				req.GetBody = func() (io.ReadCloser, error) {
					disconnect()
					return rewind, nil
				}
			}
			attempts := 0
			svc.httpUpstream = &runtimeFallbackUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				attempts++
				if mode != "rewind" {
					disconnect()
				}
				require.NoError(t, req.Context().Err(), "the current send must stay detached")
				return runtimeChainRefused(req)
			}}
			_, err = svc.doOpenAIUpstream(req, account.Proxy.URL(), account)
			t.Logf("upstream_attempts=%d", attempts)
			require.ErrorIs(t, err, syscall.ECONNREFUSED)
			require.Equal(t, 1, attempts)
			if mode == "rewind" {
				require.True(t, rewind.closed)
			}
		})
	}
}

func TestResponsesRetryDisconnect(t *testing.T) {
	for _, path := range []string{"native", "passthrough"} {
		for _, failure := range []string{"field", "compact_http", "compact_sse", "compact_stream"} {
			for _, stop := range []string{"connected", "request", "forward", "heartbeat"} {
				t.Run(path+"/"+failure+"/"+stop, func(t *testing.T) {
					body := []byte(`{"model":"gpt-5.5","input":"hello","max_output_tokens":4096}`)
					first := newOpenAIRejectedFieldTestResponse(400, `{"error":{"code":"unsupported_parameter","message":"Unsupported parameter: max_output_tokens","param":"max_output_tokens"}}`)
					if failure != "field" {
						body = []byte(`{"model":"gpt-5.5","stream":false,"instructions":"compact","input":[{"type":"message","role":"user","content":"hello"},{"type":"compaction_trigger"}]}`)
						first = newOpenAIRejectedFieldTestResponse(400, `{"error":{"code":"context_length_exceeded","message":"context window exceeded"}}`)
						if failure == "compact_sse" || failure == "compact_stream" {
							if failure == "compact_stream" {
								body = []byte(strings.Replace(string(body), `"stream":false`, `"stream":true`, 1))
							}
							first = newOpenAIRejectedFieldTestResponse(200, "event: response.failed\n"+`data: {"type":"response.failed","response":{"status":"failed","error":{"code":"context_length_exceeded","message":"context window exceeded"}}}`+"\n\n")
							first.Header.Set("Content-Type", "text/event-stream")
						}
					}
					c := newOpenAIRejectedFieldTestContext(body)
					if failure != "field" {
						MarkOpenAINativeCompactionV2(c)
					}
					client, disconnect := context.WithCancel(c.Request.Context())
					defer disconnect()
					c.Request = c.Request.WithContext(client)
					forwardCtx, cancel := context.WithCancel(context.Background())
					defer cancel()
					if stop == "heartbeat" {
						c.Writer = &headerWaitFlushSignalWriter{ResponseWriter: c.Writer, err: io.ErrClosedPipe}
						defer WrapOpenAIResponsesHeaderWait(c, true)()
					}
					account := newOpenAIRejectedFieldTestAccount()
					account.Extra["openai_passthrough"] = path == "passthrough"
					svc := newOpenAIRejectedFieldTestService(nil)
					svc.cfg.Gateway.OpenAICompactModel = "gpt-5.4"
					attempts := 0
					svc.httpUpstream = &runtimeFallbackUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
						attempts++
						if attempts == 1 {
							switch stop {
							case "request":
								disconnect()
							case "forward":
								cancel()
							case "heartbeat":
								require.ErrorIs(t, FlushGatewayResponse(c.Writer), io.ErrClosedPipe)
							}
							require.NoError(t, req.Context().Err())
							return first, nil
						}
						if failure == "compact_stream" {
							second := newOpenAIRejectedFieldTestResponse(200, "event: response.completed\n"+`data: {"type":"response.completed","response":{"id":"resp_retry","status":"completed","output":[],"usage":{"input_tokens":7,"output_tokens":3}}}`+"\n\n")
							second.Header.Set("Content-Type", "text/event-stream")
							return second, nil
						}
						return newOpenAIRejectedFieldTestResponse(200, `{"id":"resp_retry","status":"completed","output":[],"usage":{"input_tokens":7,"output_tokens":3}}`), nil
					}}
					result, err := svc.Forward(forwardCtx, c, account, body)
					budget := c.MustGet(openAIResponsesRejectedFieldRetryBudgetContextKey).(*openAIResponsesRejectedFieldRetryBudget)
					events, _ := c.Get(OpsUpstreamErrorsKey)
					recorded, _ := events.([]*OpsUpstreamErrorEvent)
					retries := 0
					for _, e := range recorded {
						if e.Kind == "retry" {
							retries++
						}
					}
					t.Logf("upstream_attempts=%d field_budget_used=%d compact_retries=%d", attempts, budget.attempts, retries)
					require.Equal(t, path == "passthrough", c.GetBool("openai_passthrough"))
					if stop == "connected" {
						require.NoError(t, err)
						require.Equal(t, 2, attempts)
						require.Equal(t, 3, result.Usage.OutputTokens)
						return
					}
					require.Equal(t, 1, attempts)
					require.Zero(t, budget.attempts)
					require.Zero(t, retries)
					require.Error(t, err)
				})
			}
		}
	}
}

func TestDetachedProxyRetryDisconnectDuringForward(t *testing.T) {
	for _, stop := range []string{"request", "heartbeat"} {
		t.Run(stop, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5.5","stream":true,"input":"hello"}`)
			c := newOpenAIRejectedFieldTestContext(body)
			client, cancel := context.WithCancel(c.Request.Context())
			defer cancel()
			c.Request = c.Request.WithContext(client)
			if stop == "heartbeat" {
				c.Writer = &headerWaitFlushSignalWriter{ResponseWriter: c.Writer, err: io.ErrClosedPipe}
				defer WrapOpenAIResponsesHeaderWait(c, true)()
			}
			svc := newOpenAIRejectedFieldTestService(nil)
			account := newOpenAIRejectedFieldTestAccount()
			account.Proxy = proxyForTest(1, "primary.invalid", 8080)
			account.ProxyID = &account.Proxy.ID
			account.Proxy.FallbackMode = FallbackModeDirect
			attempts := 0
			svc.httpUpstream = &runtimeFallbackUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				attempts++
				if stop == "heartbeat" {
					require.ErrorIs(t, FlushGatewayResponse(c.Writer), io.ErrClosedPipe)
				} else {
					cancel()
				}
				require.NoError(t, req.Context().Err())
				return runtimeChainRefused(req)
			}}
			_, err := svc.Forward(context.Background(), c, account, body)
			t.Logf("upstream_attempts=%d", attempts)
			require.Error(t, err)
			require.Equal(t, 1, attempts)
		})
	}
}

func TestResponsesRetryDisconnectCompactHeartbeat(t *testing.T) {
	c, _ := newCompactBridgeTestContext(t, true)
	c.Writer = &headerWaitFlushSignalWriter{ResponseWriter: c.Writer, err: io.ErrClosedPipe}
	defer StartOpenAICompactSSEKeepalive(c, time.Hour)()
	k := c.MustGet(openAICompactSSEKeepaliveKey).(*openAICompactSSEKeepalive)
	require.False(t, OpenAIHeaderWaitDisconnected(c))
	require.False(t, k.beat())
	require.True(t, OpenAIHeaderWaitDisconnected(c))
}

func TestResponsesRetryDisconnectWSBridge(t *testing.T) {
	payload := []byte(`{"type":"response.create","model":"gpt-5","input":"hi","truncation":"auto"}`)
	account := newOpenAIRejectedFieldTestAccount()
	c := newOpenAIRejectedFieldTestContext(payload)
	done := make(chan struct{})
	ctx := context.WithValue(c.Request.Context(), openAIWSDisconnectKey{}, (<-chan struct{})(done))
	svc := newOpenAIRejectedFieldTestService(nil)
	attempts := 0
	svc.httpUpstream = &runtimeFallbackUpstream{do: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
		attempts++
		if attempts == 1 {
			close(done)
		}
		require.NoError(t, req.Context().Err())
		return newOpenAIRejectedFieldTestResponse(400, `{"error":{"code":"invalid_parameter","param":"truncation","message":"Unsupported parameter: truncation"}}`), nil
	}}
	_, err := svc.proxyOpenAIWSHTTPBridgeTurn(ctx, c, account, "test", payload, len(payload), "gpt-5", "", "", "", "", 1, func([]byte) error { return io.EOF })
	t.Logf("upstream_attempts=%d", attempts)
	require.Error(t, err)
	require.Equal(t, 1, attempts)
}
