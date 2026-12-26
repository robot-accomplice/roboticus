package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

type sseRoundTripFunc func(req *http.Request) (*http.Response, error)

func (f sseRoundTripFunc) Do(req *http.Request) (*http.Response, error) {
	return f(req)
}

// We use a pipe-backed mock HTTP response so these tests need zero loopback sockets.
func sseResponseFromChunks(chunks []string) *http.Response {
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString("data: ")
		b.WriteString(c)
		b.WriteString("\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(b.String())),
	}
}

func openAIDeltaChunk(delta, finishReason string) string {
	var fr *string
	if finishReason != "" {
		fr = &finishReason
	}
	payload := map[string]any{
		"id":    "chatcmpl-test",
		"model": "qwen3.6",
		"choices": []map[string]any{
			{
				"delta":         map[string]any{"content": delta},
				"finish_reason": fr,
			},
		},
	}
	b, _ := json.Marshal(payload)
	return string(b)
}

// #361: A reply longer than 6144 tokens with normal text finishes cleanly.
func TestLocalComplete_LongNormalReplyOver6144TokensFinishes(t *testing.T) {
	const totalTokens = 7000
	chunks := make([]string, 0, totalTokens+1)
	for i := 0; i < totalTokens; i++ {
		chunks = append(chunks, openAIDeltaChunk(fmt.Sprintf("word%d ", i), ""))
	}
	chunks = append(chunks, openAIDeltaChunk("", FinishReasonStop))

	client, err := NewClientWithHTTP(
		&Provider{Name: "bundled-llama.cpp", URL: "http://local.test", Format: FormatOpenAI, IsLocal: true},
		sseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return sseResponseFromChunks(chunks), nil
		}),
	)
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}

	resp, err := client.Complete(context.Background(), &Request{
		Model:         "qwen3.6",
		ContextWindow: 32768,
		PromptTokens:  8496,
		Messages:      []Message{{Role: "user", Content: "write a long document"}},
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if resp.FinishReason != FinishReasonStop {
		t.Fatalf("FinishReason = %q, want %q", resp.FinishReason, FinishReasonStop)
	}
	if !strings.Contains(resp.Content, "word6999 ") {
		t.Fatalf("expected final token in content, got len=%d", len(resp.Content))
	}
}

// #361: A stream that repeats a single token ("/") stops early and records the reason.
func TestLocalComplete_SingleTokenRepetitionStopsEarlyAndRecordsReason(t *testing.T) {
	chunks := make([]string, 0, 501)
	for i := 0; i < 500; i++ {
		chunks = append(chunks, openAIDeltaChunk("/", ""))
	}
	chunks = append(chunks, openAIDeltaChunk("", FinishReasonStop))

	client, err := NewClientWithHTTP(
		&Provider{Name: "bundled-llama.cpp", URL: "http://local.test", Format: FormatOpenAI, IsLocal: true},
		sseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return sseResponseFromChunks(chunks), nil
		}),
	)
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}

	obs := &testInferenceObserver{}
	ctx := WithInferenceObserver(context.Background(), obs)
	resp, err := client.Complete(ctx, &Request{
		Model:    "qwen3.6",
		Messages: []Message{{Role: "user", Content: "inspect"}},
	})
	if err != nil {
		t.Fatalf("Complete failed: %v", err)
	}
	if resp.FinishReason != FinishReasonRepetition {
		t.Fatalf("FinishReason = %q, want %q", resp.FinishReason, FinishReasonRepetition)
	}
	if len(resp.Content) >= 250 {
		t.Fatalf("expected early stop well before 500 slashes, got %d bytes", len(resp.Content))
	}
	if !obs.hasEvent("stream_repetition_stopped") {
		t.Fatalf("expected stream_repetition_stopped observer event, got %+v", obs.eventTypes())
	}
}

// #361: A stream that repeats a short group of tokens stops early and records the reason.
func TestLocalStream_ShortGroupRepetitionStopsEarlyAndRecordsReason(t *testing.T) {
	chunks := make([]string, 0, 121)
	for i := 0; i < 120; i++ {
		chunks = append(chunks, openAIDeltaChunk("next step ", ""))
	}
	chunks = append(chunks, openAIDeltaChunk("", FinishReasonStop))

	client, err := NewClientWithHTTP(
		&Provider{Name: "bundled-llama.cpp", URL: "http://local.test", Format: FormatOpenAI, IsLocal: true},
		sseRoundTripFunc(func(req *http.Request) (*http.Response, error) {
			return sseResponseFromChunks(chunks), nil
		}),
	)
	if err != nil {
		t.Fatalf("NewClientWithHTTP: %v", err)
	}

	obs := &testInferenceObserver{}
	ctx := WithInferenceObserver(context.Background(), obs)
	ch, errs := client.Stream(ctx, &Request{
		Model:    "qwen3.6",
		Messages: []Message{{Role: "user", Content: "plan"}},
	})

	var received int
	var gotFinish string
	for c := range ch {
		received++
		if c.FinishReason != "" {
			gotFinish = c.FinishReason
		}
	}
	if err := <-errs; err != nil {
		t.Fatalf("unexpected stream error: %v", err)
	}
	if gotFinish != FinishReasonRepetition {
		t.Fatalf("stream FinishReason = %q, want %q", gotFinish, FinishReasonRepetition)
	}
	if received >= 80 {
		t.Fatalf("expected early stop before 120 chunks, received %d", received)
	}
	if !obs.hasEvent("stream_repetition_stopped") {
		t.Fatalf("expected stream_repetition_stopped observer event, got %+v", obs.eventTypes())
	}
}

// #361: A long table, a list of numbers, and code with repeated lines must NOT stop the stream.
func TestStreamRepetitionDetector_AllowsTablesNumberListsAndRepeatedCodeLines(t *testing.T) {
	t.Run("long markdown table", func(t *testing.T) {
		var d streamRepetitionDetector
		var b strings.Builder
		b.WriteString("| ID | Service | Owner | Status | Latency |\n")
		b.WriteString("| --- | --- | --- | --- | --- |\n")
		for i := 1; i <= 250; i++ {
			fmt.Fprintf(&b, "| %d | svc-%03d | team-%d | healthy | %dms |\n", i, i, i%7, 10+i%50)
		}
		for _, line := range strings.SplitAfter(b.String(), "\n") {
			if m, hit := d.Observe(line); hit {
				t.Fatalf("false positive on markdown table: %+v", m)
			}
		}
	})

	t.Run("list of numbers", func(t *testing.T) {
		var d streamRepetitionDetector
		for i := 1; i <= 1000; i++ {
			if m, hit := d.Observe(fmt.Sprintf("%d, ", i)); hit {
				t.Fatalf("false positive on number list at %d: %+v", i, m)
			}
		}
	})

	t.Run("code with repeated lines", func(t *testing.T) {
		var d streamRepetitionDetector
		var lines []string
		lines = append(lines, "func classify(code int) string {\n\tswitch code {\n")
		for i := 1; i <= 80; i++ {
			lines = append(lines, fmt.Sprintf("\tcase %d:\n\t\treturn \"code_%d\"\n", i, i))
		}
		lines = append(lines, "\tdefault:\n\t\treturn \"unknown\"\n\t}\n}\n")
		// Also include a burst of 8 identical divider comments and nested closing braces.
		for i := 0; i < 8; i++ {
			lines = append(lines, "// ----------------------------\n")
		}
		for i := 0; i < 10; i++ {
			lines = append(lines, "}\n")
		}
		for _, line := range lines {
			if m, hit := d.Observe(line); hit {
				t.Fatalf("false positive on code with repeated lines: %+v", m)
			}
		}
	})
}

// #406: A growing/mutating phrase loop (where each line repeats a long prefix
// and appends one extra word, defeating exact-period matching) must stop early.
func TestStreamRepetitionDetector_CatchesGrowingPhraseLoop(t *testing.T) {
	var d streamRepetitionDetector
	base := `I will search for "infrastructure migration risks mitigation strategies plan document approval committee members relationship graph data export format csv file path location system default directory /tmp/migration_report.csv creation date timestamp format iso 8601 example value string representation`
	suffixes := []string{"yyyy", "mm", "dd", "hh", "mm", "ss", "ms", "us", "ns", "ps", "fs", "as", "zs", "ys", "rs", "qs"}

	var acc []string
	stoppedAt := -1
	for i := 0; i < 40; i++ {
		acc = append(acc, suffixes[i%len(suffixes)])
		line := base + " " + strings.Join(acc, " ") + "\".\n"
		if _, hit := d.Observe(line); hit {
			stoppedAt = i
			break
		}
	}
	if stoppedAt < 0 {
		t.Fatalf("expected growing phrase loop to trigger stream repetition detector")
	}
	if stoppedAt >= 20 {
		t.Fatalf("expected early stop before 20 growing lines, stopped at line %d", stoppedAt)
	}
}

type testInferenceObserver struct {
	mu     sync.Mutex
	events []string
}

func (o *testInferenceObserver) RecordEvent(eventType, _, _, _ string, _ map[string]any) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.events = append(o.events, eventType)
	return "evt"
}

func (o *testInferenceObserver) RecordTimedEvent(eventType, _, _, _ string, _ time.Time, _ string, _ map[string]any) string {
	return o.RecordEvent(eventType, "", "", "", nil)
}

func (o *testInferenceObserver) SetSummaryField(string, any)          {}
func (o *testInferenceObserver) IncrementSummaryCounter(string, int) {}

func (o *testInferenceObserver) hasEvent(name string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, e := range o.events {
		if e == name {
			return true
		}
	}
	return false
}

func (o *testInferenceObserver) eventTypes() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	cp := make([]string, len(o.events))
	copy(cp, o.events)
	return cp
}
