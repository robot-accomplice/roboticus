package llm

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"roboticus/internal/core"
)

// KOP-201. A request larger than the model's context window must be refused BEFORE it is
// dispatched. Recorded failure, ~/.roboticus/state.db turn_diagnostic_events, turn
// 0b059fbf0e0c43c7ba909d0075e5bf5e:
//
//	{"error":{"code":400,"message":"request (549666 tokens) exceeds the available context size
//	(16384 tokens), try increasing it","type":"exceed_context_size_error",
//	"n_prompt_tokens":549666,"n_ctx":16384}}
//
// The provider did the arithmetic the framework never did.
func TestComplete_RefusesRequestLargerThanContextWindow(t *testing.T) {
	var dispatched atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // served-window / slot probes are not inference dispatches
			http.NotFound(w, r)
			return
		}
		dispatched.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"x","model":"qwen2.5-3b","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))
	}))
	defer srv.Close()

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{{Name: "stub", URL: srv.URL, Format: FormatOpenAI, IsLocal: true}},
		Primary:   "stub/qwen2.5-3b",
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}

	window := ContextWindowForModel("qwen2.5-3b")
	if window <= 0 {
		t.Fatalf("precondition: qwen2.5-3b must have a known window, got %d", window)
	}
	// 262144 characters at the estimator's own 4-chars-per-token ratio is about 65536
	// tokens: twice the 32768-token window.
	oversized := strings.Repeat("a ", window*4)

	_, err = svc.Complete(context.Background(), &Request{
		Model:    "stub/qwen2.5-3b",
		Messages: []Message{{Role: "user", Content: oversized}},
	})

	if n := dispatched.Load(); n != 0 {
		t.Fatalf("an oversized request reached the provider %d time(s): nothing checks size against the %d-token window before dispatch (err=%v)", n, window, err)
	}
}

// RequestTokens and RequestContextFootprint measure the SAME bytes. The guard refuses on
// RequestTokens, while the dashboard and the turn trail report the footprint. If the two ever
// disagree, a refusal cannot be explained from the recorded footprint, and an RCA reader would
// have to re-derive the number the guard actually used. The doc comment on RequestTokens claims
// this test exists, so it must.
func TestRequestTokens_AgreesWithFootprint(t *testing.T) {
	cases := []struct {
		name string
		req  *Request
	}{
		{"plain messages", &Request{Messages: []Message{
			{Role: "system", Content: "You are a careful assistant."},
			{Role: "user", Content: strings.Repeat("measure me ", 50)},
			{Role: "assistant", Content: "Understood."},
		}}},
		{"tool-call-only message", &Request{Messages: []Message{
			{Role: "user", Content: "search the ledger"},
			// No Content at all: the token floor of 1 must apply on both paths.
			{Role: "assistant", ToolCalls: []ToolCall{{
				ID: "call_1", Type: "function",
				Function: ToolCallFunc{Name: "search", Arguments: `{"q":"ledger"}`},
			}}},
			{Role: "tool", ToolCallID: "call_1"},
		}}},
		{"tool definitions", &Request{
			Messages: []Message{{Role: "user", Content: "hello"}},
			Tools: []ToolDef{
				{Type: "function", Function: ToolFuncDef{
					Name:        "search",
					Description: strings.Repeat("find a record ", 20),
					Parameters:  json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}}}`),
				}},
				{Type: "function", Function: ToolFuncDef{
					Name:        "write",
					Description: "write a record",
					Parameters:  json.RawMessage(`{"type":"object"}`),
				}},
			},
		}},
		{"multimodal content parts", &Request{Messages: []Message{
			{Role: "user", ContentParts: []ContentPart{
				{Type: "text", Text: strings.Repeat("describe this ", 10)},
			}},
		}}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			guard := RequestTokens(tc.req)
			reported := RequestContextFootprint(tc.req).UsedTokens
			if guard != reported {
				t.Fatalf("RequestTokens = %d, RequestContextFootprint().UsedTokens = %d: the guard "+
					"refuses on a number the recorded footprint does not show", guard, reported)
			}
			if guard <= 0 {
				t.Fatalf("RequestTokens = %d, want > 0: the case measures nothing", guard)
			}
		})
	}

	if n := RequestTokens(nil); n != 0 {
		t.Fatalf("RequestTokens(nil) = %d, want 0", n)
	}
}

// A refusal must carry core.ErrContextCapacity. internal/pipeline/failure_presenter.go keys on
// that category to tell the user to raise models.local_chat_host.ctx_size. A refusal under any
// other category would reach the user as a generic inference failure, with no remedy named.
func TestComplete_ContextCapacityRefusalCarriesTheCategory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // served-window / slot probes are not inference dispatches
			http.NotFound(w, r)
			return
		}
		t.Errorf("the provider was reached; the request should have been refused first")
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{{Name: "stub", URL: srv.URL, Format: FormatOpenAI, IsLocal: true}},
		Primary:   "stub/qwen2.5-3b",
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}

	window := ContextWindowForModel("qwen2.5-3b")
	_, err = svc.Complete(context.Background(), &Request{
		Model:    "stub/qwen2.5-3b",
		Messages: []Message{{Role: "user", Content: strings.Repeat("a ", window*4)}},
	})
	if err == nil {
		t.Fatal("Complete returned no error for a request larger than the window")
	}
	if !errors.Is(err, core.ErrContextCapacity) {
		t.Fatalf("error category = %v, want core.ErrContextCapacity: the failure presenter keys "+
			"on that category to name the ctx_size remedy", err)
	}
}

// The guard is PER CANDIDATE, because the window is a property of the route. A request too large
// for a small local host must still reach a larger fallback. This is the behaviour the provider's
// own 400 produced before the guard existed; the guard must keep it, minus the round trip.
func TestComplete_SkipsSmallWindowCandidateAndUsesLargerFallback(t *testing.T) {
	var smallHits, bigHits atomic.Int32
	reply := `{"id":"x","model":"m","choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`

	small := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // served-window / slot probes are not inference dispatches
			http.NotFound(w, r)
			return
		}
		smallHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	defer small.Close()
	big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // served-window / slot probes are not inference dispatches
			http.NotFound(w, r)
			return
		}
		bigHits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(reply))
	}))
	defer big.Close()

	// gemma 8192, claude 200000 (modelWindowRules). The request sits between the two.
	smallWindow := ContextWindowForModel("gemma-2b")
	bigWindow := ContextWindowForModel("claude-3-5-sonnet")
	if smallWindow <= 0 || bigWindow <= smallWindow {
		t.Fatalf("precondition: want a small and a larger known window, got %d and %d", smallWindow, bigWindow)
	}

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{
			{Name: "small", URL: small.URL, Format: FormatOpenAI, IsLocal: true},
			{Name: "big", URL: big.URL, Format: FormatOpenAI},
		},
		Primary:   "small/gemma-2b",
		Fallbacks: []string{"big/claude-3-5-sonnet"},
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}

	// Four characters per token at the estimator's ratio. Twice the small window, far under the
	// large one.
	body := strings.Repeat("a ", smallWindow*4)
	tokens := RequestTokens(&Request{Messages: []Message{{Role: "user", Content: body}}})
	if tokens <= smallWindow || tokens >= bigWindow {
		t.Fatalf("precondition: request is %d tokens, want between %d and %d", tokens, smallWindow, bigWindow)
	}

	resp, err := svc.Complete(context.Background(), &Request{
		Model:    "small/gemma-2b",
		Messages: []Message{{Role: "user", Content: body}},
	})
	if err != nil {
		t.Fatalf("Complete failed; the larger fallback should have accepted the request: %v", err)
	}
	if resp == nil || resp.Content != "ok" {
		t.Fatalf("response = %+v, want the fallback's reply", resp)
	}
	if n := smallHits.Load(); n != 0 {
		t.Fatalf("the small-window host was dispatched to %d time(s), want 0", n)
	}
	if n := bigHits.Load(); n != 1 {
		t.Fatalf("the large-window host was dispatched to %d time(s), want exactly 1", n)
	}
}

// KOP-201. The guard was first placed only on the Complete path, so every turn served by Stream
// still dispatched an oversized request and still took the provider's 400. Stream is the
// INTERACTIVE path, so that left the busiest caller unguarded while the guard read as shipped.
//
// This pins the parity: the same oversized request, on the same route, must be refused before the
// stream is opened.
func TestStream_RefusesRequestLargerThanContextWindow(t *testing.T) {
	var dispatched atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet { // served-window / slot probes are not inference dispatches
			http.NotFound(w, r)
			return
		}
		dispatched.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer srv.Close()

	svc, err := NewService(ServiceConfig{
		Providers: []Provider{{Name: "stub", URL: srv.URL, Format: FormatOpenAI, IsLocal: true}},
		Primary:   "stub/qwen2.5-3b",
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}

	window := ContextWindowForModel("qwen2.5-3b")
	if window <= 0 {
		t.Fatalf("precondition: qwen2.5-3b must have a known window, got %d", window)
	}
	oversized := strings.Repeat("a ", window*4)

	chunks, errs := svc.Stream(context.Background(), &Request{
		Model:    "stub/qwen2.5-3b",
		Messages: []Message{{Role: "user", Content: oversized}},
	})
	// Drain both channels so the refusal is observed rather than left pending.
	var streamErr error
	for chunks != nil || errs != nil {
		select {
		case _, ok := <-chunks:
			if !ok {
				chunks = nil
			}
		case e, ok := <-errs:
			if !ok {
				errs = nil
				continue
			}
			streamErr = e
		}
	}

	if n := dispatched.Load(); n != 0 {
		t.Fatalf("an oversized request opened a stream to the provider %d time(s): the stream path does not check size against the %d-token window before dispatch (err=%v)", n, window, streamErr)
	}
	if !errors.Is(streamErr, core.ErrContextCapacity) {
		t.Fatalf("stream refusal must carry core.ErrContextCapacity so the presenter can tell the user to raise ctx_size; got %v", streamErr)
	}
}
