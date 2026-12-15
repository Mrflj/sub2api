package service

import (
	"context"
	"sync/atomic"

	"github.com/gin-gonic/gin"
)

type openAIRetryClientKey struct{}

// Do not retain Gin's pooled context in a detached transport. The handler and
// forwarding contexts may differ, and a failed flush can precede cancellation.
type openAIRetryClient struct {
	done        <-chan struct{}
	writeFailed *atomic.Bool
}

func withOpenAIRetryClient(ctx context.Context, c *gin.Context) context.Context {
	if c == nil || c.Request == nil {
		return ctx
	}
	// A writer, if present, has already installed the flag before Forward.
	value, _ := c.Get(openAIWriteFailedKey)
	failed, _ := value.(*atomic.Bool)
	return context.WithValue(ctx, openAIRetryClientKey{}, openAIRetryClient{
		done: c.Request.Context().Done(), writeFailed: failed,
	})
}

// Consult these signals at retry boundaries, not when draining an upstream
// response for usage. In particular, WS drain and HTTP lease contexts can both
// legitimately outlive the downstream connection.
func openAIRetryStopped(ctx context.Context) bool {
	if ctx.Err() != nil {
		return true
	}
	client, _ := ctx.Value(openAIRetryClientKey{}).(openAIRetryClient)
	requestDone, _ := ctx.Value(upstreamClientDoneKey{}).(<-chan struct{})
	wsDone, _ := ctx.Value(openAIWSDisconnectKey{}).(<-chan struct{})
	select {
	case <-requestDone:
		return true
	case <-client.done:
		return true
	case <-wsDone:
		return true
	default:
		return client.writeFailed != nil && client.writeFailed.Load()
	}
}

// Avoid parsing or rewriting a large input once a replay is no longer possible.
// The caller rechecks before consuming the budget, since normalization takes time.
func openAIResponsesFieldRetry(ctx context.Context, c *gin.Context, status int, body, rejection []byte) ([]byte, string, bool, error) {
	if openAIResponsesAttemptError(ctx, c) != nil {
		return nil, "", false, nil
	}
	return normalizeOpenAIResponsesRejectedFieldRetryBody(status, body, rejection)
}

func openAIResponsesAttemptError(ctx context.Context, c *gin.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c != nil && c.Request != nil {
		if err := c.Request.Context().Err(); err != nil {
			return err
		}
	}
	if OpenAIHeaderWaitDisconnected(c) || openAIRetryStopped(ctx) {
		return context.Canceled
	}
	return nil
}
