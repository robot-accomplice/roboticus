// Code organization: part of package llm, split from client.go (~500-line cap):
// streaming request transport and SSE chunk reader.
package llm

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// Stream sends a streaming request and returns channels for chunks and errors.
func (c *Client) Stream(ctx context.Context, req *Request) (<-chan StreamChunk, <-chan error) {
	chunks := make(chan StreamChunk, 32)
	errs := make(chan error, 1)

	go func() {
		defer close(chunks)
		defer close(errs)

		release, err := c.acquireProviderSlot(ctx)
		if err != nil {
			errs <- err
			return
		}
		defer release()

		timeout := req.ModelCallTimeout
		if timeout <= 0 {
			timeout = c.defaultTimeout
		}
		var (
			callCtx context.Context
			cancel  context.CancelFunc
		)
		if timeout > 0 {
			callCtx, cancel = context.WithTimeout(ctx, timeout)
		} else {
			callCtx, cancel = context.WithCancel(ctx)
		}
		defer cancel()

		assignLocalCacheSlot(ctx, c, req)
		prepared, err := c.prepareRequest(req, true)
		if err != nil {
			errs <- err
			return
		}

		requestURL := c.requestURL(req.Model, true)
		httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, requestURL, bytes.NewReader(prepared.body))
		if err != nil {
			errs <- core.WrapError(core.ErrNetwork, "failed to create request", err)
			return
		}
		c.setHeaders(httpReq)

		resp, err := c.httpClient.Do(httpReq)
		if err != nil {
			errs <- core.WrapError(core.ErrNetwork, "stream request failed", err)
			return
		}
		c.recordWirePrefix(callCtx, requestURL, prepared.body)
		defer func() { _ = resp.Body.Close() }()

		// Same x402 gate as the non-streaming path: only an x402-opted-in provider's
		// 402 triggers a micropayment. A standard keyed provider's 402 ("out of
		// credits") must NOT attempt a wallet payment on the streaming path either.
		if resp.StatusCode == http.StatusPaymentRequired && c.paymentHandler != nil && c.provider.X402Enabled {
			retryResp, payErr := c.payAndRetry(callCtx, resp, prepared.body, requestURL)
			if payErr != nil {
				errs <- payErr
				return
			}
			resp = retryResp
			defer func() { _ = resp.Body.Close() }()
		}

		if resp.StatusCode != http.StatusOK {
			errs <- c.parseErrorResponse(resp)
			return
		}

		c.readSSE(callCtx, cancel, req.Model, resp.Body, chunks, errs)
	}()

	return chunks, errs
}

// readSSE parses an SSE stream into StreamChunks. For local providers, it also
// watches the token sequence for sustained periodic repetition and cancels the
// stream early with FinishReasonRepetition (#361).
func (c *Client) readSSE(ctx context.Context, cancel context.CancelFunc, model string, body io.Reader, chunks chan<- StreamChunk, errs chan<- error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	isLocal := c.provider != nil && c.provider.IsLocal
	providerName := ""
	if c.provider != nil {
		providerName = c.provider.Name
	}
	var guards localStreamGuards

	for scanner.Scan() {
		select {
		case <-ctx.Done():
			return
		default:
		}

		line := scanner.Text()

		if !strings.HasPrefix(line, "data: ") {
			continue
		}

		data := strings.TrimPrefix(line, "data: ")
		if data == "[DONE]" {
			return
		}

		chunk, err := c.unmarshalStreamChunk([]byte(data))
		if err != nil {
			log.Warn().Err(err).Str("provider", providerName).Msg("failed to parse SSE chunk")
			continue
		}

		if isLocal {
			if m, hit := guards.Observe("content", chunk.Delta); hit {
				recordStreamRepetitionStopped(ctx, providerName, model, "content", m, guards.totalByte)
				select {
				case chunks <- StreamChunk{FinishReason: FinishReasonRepetition}:
				case <-ctx.Done():
				}
				cancel()
				return
			}
			for _, tc := range chunk.ToolCalls {
				if m, hit := guards.Observe("tool_args", tc.Function.Arguments); hit {
					recordStreamRepetitionStopped(ctx, providerName, model, "tool_args", m, guards.totalByte)
					select {
					case chunks <- StreamChunk{FinishReason: FinishReasonRepetition}:
					case <-ctx.Done():
					}
					cancel()
					return
				}
			}
		}

		select {
		case chunks <- *chunk:
		case <-ctx.Done():
			return
		}
	}

	if err := scanner.Err(); err != nil {
		errs <- core.WrapError(core.ErrNetwork, "SSE stream read error", err)
	}
}
