package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

// Only explicit remote compaction is atomic. Ordinary Responses, including
// requests replaying a checkpoint, must keep streaming without this buffer.
const nativeCompactMaxBytes = 32 << 20

// Replay is in memory: the real upstream read has already enforced the first
// output deadline, even when waiting for the terminal took longer than that.
type nativeCompactReplay struct{ io.ReadCloser }

var errNativeCompactCheckpoint = errors.New("upstream compaction did not return one usable encrypted checkpoint")

// A provider may repeat the same checkpoint in added, done and completed.
// Never choose between conflicting ciphertexts or accept two output items.
type nativeCompactReceipt struct {
	added, done, terminal gjson.Result
	invalid, created      bool
}

func (r *nativeCompactReceipt) record(dst *gjson.Result, item gjson.Result) {
	if !isResponsesCompactionItemType(item.Get("type").String()) {
		return
	}
	if dst.Exists() {
		r.invalid = true
		return
	}
	*dst = item
}

func (r *nativeCompactReceipt) reconcile(response gjson.Result) ([]byte, bool, error) {
	output := response.Get("output")
	if output.Exists() && output.Type != gjson.Null && !output.IsArray() {
		return nil, false, errNativeCompactCheckpoint
	}
	pos := -1
	output.ForEach(func(k, item gjson.Result) bool {
		if isResponsesCompactionItemType(item.Get("type").String()) {
			pos = int(k.Int())
			r.record(&r.terminal, item)
		}
		return true
	})
	if r.invalid {
		return nil, false, errNativeCompactCheckpoint
	}
	var checkpoint gjson.Result
	var id, cipher string
	for _, item := range []gjson.Result{r.terminal, r.done, r.added} {
		if !item.Exists() {
			continue
		}
		itemID := item.Get("id").String()
		if itemID != "" {
			if id != "" && id != itemID {
				return nil, false, errNativeCompactCheckpoint
			}
			id = itemID
		}
		value := item.Get("encrypted_content")
		if value.Type != gjson.String || strings.TrimSpace(value.Str) == "" {
			continue
		}
		if cipher != "" && value.Str != cipher {
			return nil, false, errNativeCompactCheckpoint
		}
		cipher = value.Str
		if !checkpoint.Exists() {
			checkpoint = item
		}
	}
	if !checkpoint.Exists() {
		return nil, false, errNativeCompactCheckpoint
	}
	// Never promote a provisional encrypted fragment into a completed item.
	if status := checkpoint.Get("status").Str; status != "" && status != "completed" {
		return nil, false, errNativeCompactCheckpoint
	}
	// Retain the native wire and every extension when the client and the
	// terminal already see the same complete checkpoint.
	raw := []byte(response.Raw)
	if r.done.Get("encrypted_content").Str == cipher && r.terminal.Get("encrypted_content").Str == cipher && r.added.Exists() && r.created {
		return raw, false, nil
	}
	if r.terminal.Get("encrypted_content").Str != cipher {
		var err error
		if pos >= 0 {
			// Retain the terminal's summary and any provider-specific fields.
			raw, err = sjson.SetBytes(raw, "output."+strconv.Itoa(pos)+".encrypted_content", cipher)
		} else {
			raw, err = sjson.SetRawBytes(raw, "output.-1", []byte(checkpoint.Raw))
		}
		if err != nil {
			return nil, false, err
		}
	}
	return raw, true, nil
}

// Hold the response until a terminal, not until TCP EOF. The existing read
// pump enforces cancellation, idle timeout and bounded lines. No tentative OK
// or partial encrypted item may escape and make a retry unsafe.
func (s *OpenAIGatewayService) readNativeCompact(ctx context.Context, resp *http.Response, firstDeadline time.Time) ([]byte, error) {
	limit := nativeCompactMaxBytes
	var idle time.Duration
	if s.cfg != nil {
		if n := s.cfg.Gateway.MaxLineSize; n > 0 {
			limit = min(limit, n)
		}
		idle = time.Duration(s.cfg.Gateway.StreamDataIntervalTimeout) * time.Second
	}
	pump := newOpenAISSEReadPump(resp.Body, limit)
	defer pump.Close()
	pump.firstOutputDeadline = firstDeadline
	bareError := false
	var wire bytes.Buffer
	var receipt nativeCompactReceipt
	var event string
	for pump.Next(ctx, idle, nil, nil) {
		line := pump.Text()
		if wire.Len()+len(line)+2 > nativeCompactMaxBytes {
			return nil, errors.New("upstream compaction response exceeds buffer limit")
		}
		wire.WriteString(line)
		wire.WriteByte('\n')
		if v, ok := extractOpenAISSEEventLine(line); ok {
			event = v
			continue
		}
		if line == "" {
			event = ""
			continue
		}
		data, isData := extractOpenAISSEDataLine(line)
		if !isData {
			if !strings.HasPrefix(strings.TrimSpace(line), "{") {
				continue
			}
			data = line
		}
		if data == "[DONE]" {
			break
		}
		if !gjson.Valid(data) {
			continue
		}
		frame := gjson.Parse(data)
		kind := frame.Get("type").String()
		if kind != "response.completed" && kind != "response.done" {
			kind = effectiveOpenAISSEEventType([]byte(data), event)
		}
		if !isData && (frame.Get("output").IsArray() || frame.Get("error").IsObject()) {
			kind = "response.completed"
		}
		if !openAIStreamEventTypeIsTerminal(kind) && (openAIStreamDataStartsClientOutput(data, kind) || openAIStreamDataIsOpaquePreamble(data, kind)) {
			pump.firstOutputDeadline = time.Time{}
			observeOpenAIHTTPProgress(ctx)
		}
		switch kind {
		case "response.created":
			receipt.created = true
		case "response.output_item.added":
			receipt.record(&receipt.added, frame.Get("item"))
		case "response.output_item.done":
			receipt.record(&receipt.done, frame.Get("item"))
		case "error", "response.error":
			// A bare error may be followed by an authoritative failed event
			// carrying usage, or even a successful completed event.
			bareError = true
			if idle <= 0 {
				idle = 5 * time.Second
			}
		case "response.failed", "response.incomplete", "response.cancelled", "response.canceled":
			// Leave structured failures to the existing retry / policy handlers.
			wire.WriteByte('\n')
			return wire.Bytes(), nil
		case "response.completed", "response.done":
			response := frame.Get("response")
			if !response.Exists() {
				response = frame
			}
			if status := response.Get("status").String(); (status != "" && status != "completed") || openAIResponsesCompletedHasError([]byte(data)) {
				// A provider can wrap a failed response in a completed envelope.
				// Do not replay a false success or spend the checkpoint retry on it.
				terminal := "response.failed"
				switch status {
				case "incomplete", "cancelled", "canceled":
					terminal = "response." + status
				}
				failed, err := sjson.SetBytes([]byte(data), "type", terminal)
				if err != nil {
					return nil, err
				}
				return []byte("event: " + terminal + "\ndata: " + string(failed) + "\n\n"), nil
			}
			normalized, rebuild, err := receipt.reconcile(response)
			if err != nil {
				return nil, err
			}
			if rebuild || !isData || bareError {
				// The legacy bridge drops unparseable usage. Preserve billable counts
				// when the provider omitted only the redundant total.
				usage := response.Get("usage")
				in, out := usage.Get("input_tokens"), usage.Get("output_tokens")
				if in.Type == gjson.Number && out.Type == gjson.Number && !usage.Get("total_tokens").Exists() {
					normalized, err = sjson.SetBytes(normalized, "usage.total_tokens", in.Int()+out.Int())
					if err != nil {
						return nil, err
					}
				}
				payload, ok := buildOpenAICompactSSEPayloadWithLifecycle(normalized, true)
				if !ok {
					return nil, errNativeCompactCheckpoint
				}
				return payload, nil
			}
			wire.WriteByte('\n')
			return wire.Bytes(), nil
		}
	}
	if bareError && ctx.Err() == nil {
		wire.WriteByte('\n')
		return wire.Bytes(), nil
	}
	if err := pump.Err(); err != nil {
		return nil, err
	}
	return nil, errNativeCompactCheckpoint
}

// Native and passthrough use the same single, same-account retry budget. A
// retry re-enters the original send loop including admission and route guards.
func (s *OpenAIGatewayService) checkNativeCompact(ctx context.Context, c *gin.Context, account *Account, resp *http.Response, retried, pass bool, start time.Time, model, effort string) (bool, error) {
	var deadline time.Time
	timeout := s.openAIFirstOutputTimeout(effort)
	if timeout > 0 {
		deadline = start.Add(timeout)
	}
	stop := s.startOpenAIHeaderWaitKeepalive(c, true)
	payload, err := s.readNativeCompact(ctx, resp, deadline)
	stop()
	if phaseErr := openAIHTTPPhaseError(resp); phaseErr != nil {
		return false, handleOpenAIHTTPPhaseError(c, account, phaseErr)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if err == nil {
		resp.Body = nativeCompactReplay{io.NopCloser(bytes.NewReader(payload))}
		if resp.Header == nil {
			resp.Header = make(http.Header)
		}
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
		resp.Header.Set("Content-Type", "text/event-stream")
		return false, nil
	}
	if OpenAIHeaderWaitDisconnected(c) || (c != nil && c.Request != nil && c.Request.Context().Err() != nil) {
		return false, context.Canceled
	}
	if errors.Is(err, errOpenAISSEFirstOutput) {
		return false, s.newOpenAIFirstOutputTimeoutError(ctx, c, account, opsUpstreamProxyID(account), opsUpstreamProxyName(account), start, model, effort, timeout, "semantic_output", resp.Header)
	}
	retry := errors.Is(err, errNativeCompactCheckpoint) && !retried && !openAIStreamClientOutputStarted(c, false) &&
		!isControlledExperiment(ctx) && !account.IsCopilotSDKEnabled() && !openAIAgentRecoveryPreservesHistory(ctx)
	kind := "protocol_error"
	if retry {
		kind = "retry"
	}
	message := "upstream compaction stream could not be validated"
	if errors.Is(err, errNativeCompactCheckpoint) {
		message = errNativeCompactCheckpoint.Error()
	}
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		Platform: account.Platform, AccountID: account.ID, AccountName: account.Name,
		ProxyID: opsUpstreamProxyID(account), ProxyName: opsUpstreamProxyName(account),
		UpstreamStatusCode: resp.StatusCode, UpstreamRequestID: resp.Header.Get("x-request-id"),
		Kind: kind, Reason: "invalid_compaction_response", Message: message, Passthrough: pass,
	})
	if retry {
		beginUpstreamResponseModelObservation(c)
		return true, nil
	}
	if openAIStreamClientOutputStarted(c, false) {
		return false, err
	}
	return false, s.writeOpenAINonStreamingProtocolError(resp, c, message)
}
