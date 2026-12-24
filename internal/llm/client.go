package llm

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/httpx"
)

type preparedRequest struct {
	body                 []byte
	messageNormalization ProviderMessageNormalizationResult
}

// Per-provider call timeout defaults used when a provider does not specify its
// own TimeoutSecs. Local providers get a longer budget because on-host models
// can be substantially slower to first byte than remote APIs.
//
// The local default is 600s, not 300s, because 300s was a MARGIN failure, not a
// sane bound. RCA 2026-08-03 (baseline-primary soak, long_mixed_topic_continuity):
// turns that COMPLETE take 174-240s of real inference, so a 300s cap ran on a
// 25-70% margin, and as the scenario's context grew the completing turns crept
// across the line and were killed mid-call at exactly 300s -- on both an 8B dense
// and a 3.7x-faster MoE, the identical ~301s being the tell that the cap, not the
// model, was firing. The time varies with OUTPUT length, which is unknown at call
// start, so no context-scaled formula predicts it; the honest fix is a bound with
// real headroom over the observed band. 600s clears the 240s completing max ~2.5x
// while staying well under the soak's 1200s per-turn budget, so a call still making
// progress is not killed but a genuinely stuck one is. Operators tune per provider
// via TimeoutSecs (config_models.go timeouts / provider timeout_seconds).
const (
	defaultRemoteCallTimeout = 120 * time.Second
	defaultLocalCallTimeout  = 600 * time.Second
)

// acquireProviderSlot blocks until a concurrency slot is free for this client's
// provider, or ctx is done. It returns a release func that is always safe to call
// (a no-op for uncapped providers). Acquisition respects ctx so a caller timeout or
// cancellation never wedges on a busy local host. The slot is held across the whole
// request so each in-flight call owns a dedicated llama-server slot.
func (c *Client) acquireProviderSlot(ctx context.Context) (func(), error) {
	p := c.provider
	if p == nil || p.MaxConcurrency <= 0 {
		return func() {}, nil
	}
	st := getProviderSlotState(p.Name, p.MaxConcurrency)

	// Fast path: slot is immediately free, zero queue wait.
	select {
	case st.sem <- struct{}{}:
		st.inFlight.Add(1)
		var once sync.Once
		return func() {
			once.Do(func() {
				st.inFlight.Add(-1)
				<-st.sem
			})
		}, nil
	default:
	}

	// Slow path: record live queue position and wait duration on the turn's tracker.
	tracker := QueueWaitFromContext(ctx)
	ahead := int(st.waiting.Add(1))
	tracker.EnterQueue(p.Name, ahead)
	waitStart := time.Now()
	defer func() {
		st.waiting.Add(-1)
		tracker.LeaveQueue(time.Since(waitStart))
	}()

	select {
	case st.sem <- struct{}{}:
		st.inFlight.Add(1)
		var once sync.Once
		return func() {
			once.Do(func() {
				st.inFlight.Add(-1)
				<-st.sem
			})
		}, nil
	case <-ctx.Done():
		return func() {}, ctx.Err()
	}
}

// PaymentHandler handles x402 micropayment negotiation when an LLM provider
// returns HTTP 402. Implementations parse the payment requirements from the
// response body, validate them (including safety rails), sign the payment,
// and return the value for the X-Payment header.
type PaymentHandler interface {
	HandlePayment(ctx context.Context, body []byte) (paymentHeader string, err error)
}

// Client is a single-provider HTTP client that speaks the provider's native
// format. It implements Completer.
type Client struct {
	provider       *Provider
	httpClient     httpx.HTTPDoer
	defaultTimeout time.Duration
	apiKey         string
	paymentHandler PaymentHandler
	// images is what this process observed about the route reading images: a /props answer, or an
	// "image input is not supported" rejection (llama-server without --mmproj).
	images imageCapability
}

// rejectsImages reports whether this route cannot read image parts: by config, or because it
// already rejected one at runtime.
func (c *Client) rejectsImages() bool {
	if c.provider.Behavior.RejectImageContent {
		return true
	}
	known, reads, _ := c.images.state()
	return known && !reads
}

// NewClient creates a Client for the given provider, resolving the API key at construction time.
// Keys come from the keystore only, via the installed resolver (see key_resolver.go); there is no
// environment variable fallback.
func NewClient(p *Provider) (*Client, error) {
	var apiKey string
	if !p.IsLocal {
		// Keys come from the keystore only. No env var fallback.
		// Priority:
		// 1. Explicit api_key_ref (keystore reference or "keystore:name")
		// 2. Conventional keystore name: {provider}_api_key
		resolve := keyResolverFor(p)
		for _, ref := range core.ProviderKeyLookupNames(p.Name, p.APIKeyRef) {
			if apiKey = resolve(ref); apiKey != "" {
				break
			}
		}
		// Non-local providers without a key will fail at request time,
		// not at construction — this allows the service to start even
		// when some providers are unconfigured.
	}

	providerTimeout := defaultProviderTimeout(p)

	return &Client{
		provider: p,
		// Wrapped so EVERY provider response is observed for rate-limit signals (KOP-191 (#439)),
		// including call sites added later.
		httpClient: withRateLimitCapture(&http.Client{
			// Per-call deadlines are carried by the request context. A fixed
			// http.Client timeout would silently override longer baseline
			// model-call budgets.
			Timeout: 0,
			Transport: &http.Transport{
				DialContext:         (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
				MaxIdleConnsPerHost: 10,
				IdleConnTimeout:     90 * time.Second,
			},
		}, p.Name),
		defaultTimeout: providerTimeout,
		apiKey:         apiKey,
	}, nil
}

// NewClientWithHTTP creates a Client with an injected HTTP implementation.
// Use this in tests to provide a mock HTTPDoer.
func NewClientWithHTTP(p *Provider, httpClient httpx.HTTPDoer) (*Client, error) {
	var apiKey string
	// Keys from keystore only — no env var lookup.
	if !p.IsLocal {
		resolve := keyResolverFor(p)
		for _, ref := range core.ProviderKeyLookupNames(p.Name, p.APIKeyRef) {
			if apiKey = resolve(ref); apiKey != "" {
				break
			}
		}
	}
	return &Client{
		provider:       p,
		httpClient:     withRateLimitCapture(httpClient, p.Name),
		defaultTimeout: defaultProviderTimeout(p),
		apiKey:         apiKey,
	}, nil
}

// SetPaymentHandler configures an x402 micropayment handler. When set, HTTP 402
// responses from providers trigger automatic payment negotiation and retry.
func (c *Client) SetPaymentHandler(h PaymentHandler) {
	c.paymentHandler = h
}

// Complete sends a request and returns the full response. Local OpenAI-compatible
// providers stream internally so runaway token repetition can be cancelled early (#361).
func (c *Client) Complete(ctx context.Context, req *Request) (*Response, error) {
	prepared, err := c.prepareRequest(req, c.shouldStreamComplete())
	if err != nil {
		return nil, err
	}
	release, err := c.acquireProviderSlot(ctx)
	if err != nil {
		return nil, err
	}
	defer release()
	resp, _, err := c.completePrepared(ctx, prepared, req.Model, req.ModelCallTimeout)
	return resp, err
}

func defaultProviderTimeout(p *Provider) time.Duration {
	if p == nil {
		return defaultRemoteCallTimeout
	}
	if p.TimeoutSecs > 0 {
		return time.Duration(p.TimeoutSecs) * time.Second
	}
	if p.IsLocal {
		return defaultLocalCallTimeout
	}
	return defaultRemoteCallTimeout
}

func (c *Client) prepareRequest(req *Request, stream bool) (*preparedRequest, error) {
	req.Stream = stream
	if err := c.validateContentCapabilities(req); err != nil {
		return nil, err
	}
	c.conformSamplingParameters(req)
	var (
		body []byte
		err  error
	)
	meta := c.normalizeProviderMessages(req)
	if meta.Disposition == ToolMessageTransformFailed || meta.Disposition == ToolMessageNoQualifiedTransformer {
		return nil, core.NewError(core.ErrLLM, fmt.Sprintf("provider message normalization failed: %s", meta.Reason))
	}
	switch serializerKindForFormat(c.provider.Format) {
	case serializerOpenAIResponses:
		body, err = c.marshalOpenAIResponsesWithMessages(req, meta.Messages)
	case serializerAnthropic:
		body, err = c.marshalAnthropicWithMessages(req, meta.Messages)
	case serializerGoogle:
		body, err = c.marshalGoogleWithMessages(req, meta.Messages)
	default:
		body, err = c.marshalOpenAICompatibleWithMessages(req, meta.Messages)
	}
	if err != nil {
		return nil, err
	}
	return &preparedRequest{body: body, messageNormalization: meta}, nil
}

func (c *Client) validateContentCapabilities(req *Request) error {
	if c == nil || c.provider == nil || !c.rejectsImages() {
		return nil
	}
	for _, msg := range req.Messages {
		for _, part := range msg.ContentParts {
			if isImageContentPart(part) {
				return core.NewError(core.ErrLLM, fmt.Sprintf(
					"provider %s does not support image content for model %s; select a vision-capable route or enable centralized vision preprocessing",
					c.provider.Name,
					firstNonEmpty(req.Model, "unknown"),
				))
			}
		}
	}
	return nil
}

func isImageContentPart(part ContentPart) bool {
	switch part.Type {
	case ContentPartImageURL, ContentPartImageBase64, ContentPartCameraFrame:
		return true
	default:
		return false
	}
}

func (c *Client) normalizeProviderMessages(req *Request) ProviderMessageNormalizationResult {
	return NewToolMessageNormalizationFactory().NormalizeProviderMessages(ProviderMessageNormalizationInput{
		Format:                       c.provider.Format,
		Behavior:                     c.provider.Behavior,
		Messages:                     req.Messages,
		DisableStructuredToolHistory: len(req.Tools) == 0,
	})
}

func (c *Client) completePrepared(ctx context.Context, prepared *preparedRequest, model string, timeout time.Duration) (*Response, []byte, error) {
	if timeout <= 0 {
		timeout = c.defaultTimeout
	}
	var cancel context.CancelFunc
	if timeout > 0 {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	} else {
		ctx, cancel = context.WithCancel(ctx)
	}
	defer cancel()
	requestURL := c.requestURL(model, false)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(prepared.body))
	if err != nil {
		return nil, nil, core.WrapError(core.ErrNetwork, "failed to create request", err)
	}
	c.setHeaders(httpReq)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, nil, core.WrapError(core.ErrNetwork, "request failed", err)
	}
	c.recordWirePrefix(ctx, requestURL, prepared.body)
	defer func() { _ = resp.Body.Close() }()

	// x402 micropayment: if an x402-opted-in provider returns 402 and we have a
	// handler, attempt to pay and retry exactly once. A 402 from any other provider
	// means "out of credits" — it falls through to parseErrorResponseBody, which maps
	// it to ErrCreditExhausted, instead of triggering an on-chain wallet payment.
	if resp.StatusCode == http.StatusPaymentRequired && c.paymentHandler != nil && c.provider.X402Enabled {
		retryResp, payErr := c.payAndRetry(ctx, resp, prepared.body, requestURL)
		if payErr != nil {
			return nil, nil, payErr
		}
		resp = retryResp
		defer func() { _ = resp.Body.Close() }()
	}

	if resp.StatusCode == http.StatusOK && isEventStreamResponse(resp) {
		return c.readOpenAISSEToResponse(ctx, cancel, resp.Body, model)
	}

	rawBody, readErr := io.ReadAll(resp.Body)
	if readErr != nil {
		return nil, nil, core.WrapError(core.ErrNetwork, "failed to read response body", readErr)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, rawBody, c.parseErrorResponseBody(resp.StatusCode, rawBody)
	}

	parsed, err := c.unmarshalResponse(bytes.NewReader(rawBody), model)
	return parsed, rawBody, err
}

// handle402 reads the 402 response body and delegates to the payment handler.
// It returns the X-Payment header value on success.
func (c *Client) handle402(ctx context.Context, resp *http.Response) (string, error) {
	respBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", core.WrapError(core.ErrNetwork, "failed to read 402 body", err)
	}

	log.Info().Str("provider", c.provider.Name).Msg("received 402, attempting x402 payment")

	paymentHeader, err := c.paymentHandler.HandlePayment(ctx, respBody)
	if err != nil {
		return "", core.WrapError(core.ErrWallet, "x402 payment failed", err)
	}
	return paymentHeader, nil
}

// payAndRetry handles an HTTP 402 response by reading the payment requirements,
// negotiating payment via the configured handler, and re-issuing the same
// request once with the resulting X-Payment header. It returns the retry
// response (whose body the caller must close) or an error. Shared by the
// non-streaming and streaming paths so the 402 retry logic lives in one place.
func (c *Client) payAndRetry(ctx context.Context, resp *http.Response, body []byte, requestURL string) (*http.Response, error) {
	paymentHeader, err := c.handle402(ctx, resp)
	if err != nil {
		return nil, err
	}

	retryReq, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, bytes.NewReader(body))
	if err != nil {
		return nil, core.WrapError(core.ErrNetwork, "failed to create payment retry request", err)
	}
	c.setHeaders(retryReq)
	retryReq.Header.Set("X-Payment", paymentHeader)

	retryResp, err := c.httpClient.Do(retryReq)
	if err != nil {
		return nil, core.WrapError(core.ErrNetwork, "payment retry request failed", err)
	}
	return retryResp, nil
}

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
