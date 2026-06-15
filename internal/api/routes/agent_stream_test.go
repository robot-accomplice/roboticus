// Code organization: test file split by responsibility (~500-line cap).

package routes

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
)

func TestAgentMessageStream_EmitsTypedLifecycleEvents(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"},\"finish_reason\":null}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\" world\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()

	svc, err := llm.NewService(llm.ServiceConfig{
		Primary: "stream-provider/gpt-stream",
		Providers: []llm.Provider{{
			Name:   "stream-provider",
			URL:    upstream.URL,
			Format: llm.FormatOpenAI,
		}},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID: "s-stream",
		TurnID:    "t-stream",
		Stream:    true,
		StreamRequest: &llm.Request{
			Model:    "stream-provider/gpt-stream",
			Messages: []llm.Message{{Role: "user", Content: "hello"}},
		},
	}}
	handler := AgentMessageStream(runner, svc, "Duncan")

	body, err := json.Marshal(map[string]any{"content": "hello", "session_id": "s-stream"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/agent/message/stream", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	stream := rec.Body.String()
	for _, needle := range []string{
		`"type":"stream_start"`,
		`"type":"chunk"`,
		`"delta":"Hello world"`,
		`"type":"stream_end"`,
		`"turn_id":"t-stream"`,
	} {
		if !strings.Contains(stream, needle) {
			t.Fatalf("stream missing %s in:\n%s", needle, stream)
		}
	}
	if strings.Contains(stream, `data: [DONE]`) {
		t.Fatalf("web chat stream should use typed stream_end instead of raw [DONE]:\n%s", stream)
	}
}

func TestAgentMessageStream_EmitsTypedErrorOnProviderFailure(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":{"message":"provider unavailable"}}`))
	}))
	defer upstream.Close()

	svc, err := llm.NewService(llm.ServiceConfig{
		Primary: "stream-provider/gpt-stream",
		Providers: []llm.Provider{{
			Name:   "stream-provider",
			URL:    upstream.URL,
			Format: llm.FormatOpenAI,
		}},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID: "s-stream",
		TurnID:    "t-stream",
		Stream:    true,
		StreamRequest: &llm.Request{
			Model:    "stream-provider/gpt-stream",
			Messages: []llm.Message{{Role: "user", Content: "hello"}},
		},
	}}
	handler := AgentMessageStream(runner, svc, "Duncan")

	body, err := json.Marshal(map[string]any{"content": "hello", "session_id": "s-stream"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/agent/message/stream", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	stream := rec.Body.String()
	for _, needle := range []string{
		`"type":"stream_start"`,
		`"type":"error"`,
		`provider unavailable`,
	} {
		if !strings.Contains(stream, needle) {
			t.Fatalf("stream missing %s in:\n%s", needle, stream)
		}
	}
	if strings.Contains(stream, `"type":"stream_end"`) {
		t.Fatalf("failed provider stream must not claim normal stream_end:\n%s", stream)
	}
}

func TestAgentMessageStream_EmitsTypedErrorWhenFinalizationRejectsEmptyContent(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"   \"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()

	svc, err := llm.NewService(llm.ServiceConfig{
		Primary: "stream-provider/gpt-stream",
		Providers: []llm.Provider{{
			Name:   "stream-provider",
			URL:    upstream.URL,
			Format: llm.FormatOpenAI,
		}},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID: "s-stream",
		TurnID:    "t-stream-empty",
		Stream:    true,
		StreamRequest: &llm.Request{
			Model:    "stream-provider/gpt-stream",
			Messages: []llm.Message{{Role: "user", Content: "hello"}},
		},
	}}
	handler := AgentMessageStream(runner, svc, "Duncan", erringStreamFinalizer{})

	body, err := json.Marshal(map[string]any{"content": "hello", "session_id": "s-stream"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/agent/message/stream", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	stream := rec.Body.String()
	for _, needle := range []string{
		`"type":"stream_start"`,
		`"type":"error"`,
		`couldn't get an answer we were confident enough to send.`,
		`"turn_id":"t-stream-empty"`,
	} {
		if !strings.Contains(stream, needle) {
			t.Fatalf("stream missing %s in:\n%s", needle, stream)
		}
	}
	for _, leaked := range []string{
		"guard retries exhausted",
		"stream finalization rejected empty assistant content",
	} {
		if strings.Contains(stream, leaked) {
			t.Fatalf("stream leaked raw framework detail %q in:\n%s", leaked, stream)
		}
	}
	if strings.Contains(stream, `"type":"stream_end"`) {
		t.Fatalf("empty stream must not claim normal stream_end:\n%s", stream)
	}
}

func TestAgentMessageStream_DoesNotEmitUnfinalizedAssistantText(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"<<<TRUST_BOUNDARY:abc>>>\"},\"finish_reason\":null}]}\n\n"))
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"\\n[END_OF_HISTORY]\"},\"finish_reason\":\"stop\"}]}\n\n"))
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	defer upstream.Close()

	svc, err := llm.NewService(llm.ServiceConfig{
		Primary: "stream-provider/gpt-stream",
		Providers: []llm.Provider{{
			Name:   "stream-provider",
			URL:    upstream.URL,
			Format: llm.FormatOpenAI,
		}},
	}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}

	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID: "s-stream",
		TurnID:    "t-stream-unverified",
		Stream:    true,
		StreamRequest: &llm.Request{
			Model:    "stream-provider/gpt-stream",
			Messages: []llm.Message{{Role: "user", Content: "hello"}},
		},
	}}
	handler := AgentMessageStream(runner, svc, "Duncan", erringStreamFinalizer{})

	body, err := json.Marshal(map[string]any{"content": "hello", "session_id": "s-stream"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest("POST", "/api/agent/message/stream", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	stream := rec.Body.String()
	if !strings.Contains(stream, `"type":"stream_start"`) || !strings.Contains(stream, `"type":"error"`) {
		t.Fatalf("stream should emit typed lifecycle start/error:\n%s", stream)
	}
	for _, leaked := range []string{"TRUST_BOUNDARY", "[END_OF_HISTORY]", `"type":"chunk"`} {
		if strings.Contains(stream, leaked) {
			t.Fatalf("stream leaked unfinalized assistant text %q in:\n%s", leaked, stream)
		}
	}
}
