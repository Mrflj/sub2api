package service

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestForwardAsAnthropic_ClaudeOpusToGPT61SolPreservesChangedLongHistory(t *testing.T) {
	gin.SetMode(gin.TestMode)

	messages := make([]any, 0, 15)
	messages = append(messages, map[string]any{"role": "user", "content": "ORIGINAL_TASK_MARKER"})
	for index := 0; index < 7; index++ {
		messages = append(messages,
			map[string]any{"role": "assistant", "content": fmt.Sprintf("earlier-answer-%02d", index)},
			map[string]any{"role": "user", "content": fmt.Sprintf("earlier-question-%02d", index)},
		)
	}

	makeBody := func(history []any) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"model": "claude-opus-5-5", "system": "GROUP_SYSTEM_MARKER",
			"max_tokens": 32, "stream": false, "messages": history,
		})
		require.NoError(t, err)
		return body
	}

	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		openAICompatSSECompletedResponse("resp_first", "gpt-6.1-sol"),
		openAICompatSSECompletedResponse("resp_second", "gpt-6.1-sol"),
		openAICompatSSECompletedResponse("resp_compacted", "gpt-6.1-sol"),
	}}
	svc := &OpenAIGatewayService{httpUpstream: upstream}
	account := rawGPT56ResponsesAPIKeyAccount("claude-opus-5-5", "gpt-6.1-sol")
	call := func(body []byte) {
		t.Helper()
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewReader(body))
		result, err := svc.ForwardAsAnthropic(context.Background(), c, account, body, "stable-session", "gpt-6.1-sol")
		require.NoError(t, err)
		require.NotNil(t, result)
	}

	firstBody := makeBody(messages)
	call(firstBody)
	firstSent := upstream.bodies[0]
	require.Equal(t, "gpt-6.1-sol", gjson.GetBytes(firstSent, "model").String())
	require.False(t, gjson.GetBytes(firstSent, "previous_response_id").Exists())
	require.Equal(t, int64(16), gjson.GetBytes(firstSent, "input.#").Int())
	require.Contains(t, string(firstSent), "ORIGINAL_TASK_MARKER")
	require.Equal(t, "GROUP_SYSTEM_MARKER", gjson.GetBytes(firstSent, "input.0.content.0.text").String())

	continuedMessages := append([]any(nil), messages...)
	continuedMessages = append(continuedMessages,
		map[string]any{"role": "assistant", "content": "ok"},
		map[string]any{"role": "user", "content": "NEXT_TURN_MARKER"},
	)
	call(makeBody(continuedMessages))
	continuedSent := upstream.bodies[1]
	require.Equal(t, "resp_first", gjson.GetBytes(continuedSent, "previous_response_id").String())
	require.Equal(t, int64(2), gjson.GetBytes(continuedSent, "input.#").Int())
	require.Equal(t, "GROUP_SYSTEM_MARKER", gjson.GetBytes(continuedSent, "input.0.content.0.text").String())
	require.Equal(t, "NEXT_TURN_MARKER", gjson.GetBytes(continuedSent, "input.1.content.0.text").String())
	require.NotContains(t, string(continuedSent), "ORIGINAL_TASK_MARKER")

	compactedMessages := make([]any, 0, 15)
	compactedMessages = append(compactedMessages, map[string]any{"role": "user", "content": "COMPACTED_SUMMARY_MARKER"})
	for index := 0; index < 7; index++ {
		compactedMessages = append(compactedMessages,
			map[string]any{"role": "assistant", "content": fmt.Sprintf("todo-result-%02d", index)},
			map[string]any{"role": "user", "content": fmt.Sprintf("followup-%02d", index)},
		)
	}
	compactedMessages[len(compactedMessages)-1] = map[string]any{"role": "user", "content": "COMPACTED_TAIL_MARKER"}
	call(makeBody(compactedMessages))
	compactedSent := upstream.bodies[2]
	require.Equal(t, "gpt-6.1-sol", gjson.GetBytes(compactedSent, "model").String())
	require.False(t, gjson.GetBytes(compactedSent, "previous_response_id").Exists())
	require.Equal(t, int64(16), gjson.GetBytes(compactedSent, "input.#").Int())
	require.Equal(t, "GROUP_SYSTEM_MARKER", gjson.GetBytes(compactedSent, "input.0.content.0.text").String())
	require.Contains(t, string(compactedSent), "COMPACTED_SUMMARY_MARKER")
	require.Contains(t, string(compactedSent), "COMPACTED_TAIL_MARKER")
	require.NotContains(t, string(compactedSent), "ORIGINAL_TASK_MARKER")
}

func TestGetOpenAICompatSessionResponseBindingKeepsContinuationDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc := &OpenAIGatewayService{}
	account := rawGPT56ResponsesAPIKeyAccount("claude-opus-5-5", "gpt-6.1-sol")
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	svc.disableOpenAICompatSessionContinuation(context.Background(), c, account, "stable-session")
	_, ok := svc.getOpenAICompatSessionResponseBinding(context.Background(), c, account, "stable-session")
	require.False(t, ok)
	require.True(t, svc.isOpenAICompatSessionContinuationDisabled(context.Background(), c, account, "stable-session"))
}
