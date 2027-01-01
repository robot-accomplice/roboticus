package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/pipeline/turndiag"
	"roboticus/internal/testutil"
)

func TestAgentStatus(t *testing.T) {
	// Create a minimal LLM service for status.
	svc, err := llm.NewService(llm.ServiceConfig{}, nil)
	if err != nil {
		t.Skipf("no LLM service: %v", err)
	}
	cfg := core.DefaultConfig()
	handler := AgentStatus(svc, &cfg, func() llm.EmbeddingTier { return llm.EmbeddingTier{} })
	req := httptest.NewRequest("GET", "/api/agent/status", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d", rec.Code)
	}
}

func TestAgentCard(t *testing.T) {
	handler := AgentCard()
	req := httptest.NewRequest("GET", "/.well-known/agent.json", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["name"] != "roboticus" {
		t.Errorf("name = %v", body["name"])
	}
	if body["version"] != "dev" {
		t.Errorf("version = %v, want dev", body["version"])
	}
}

func TestHealth(t *testing.T) {
	handler := Health(nil, nil)
	req := httptest.NewRequest("GET", "/api/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d", rec.Code)
	}
	body := jsonBody(t, rec)
	if body["status"] != "ok" {
		t.Errorf("status = %v", body["status"])
	}
	if body["version"] != "dev" {
		t.Errorf("version = %v, want dev", body["version"])
	}
}

func TestHealth_WithStore(t *testing.T) {
	store := testutil.TempStore(t)
	handler := Health(store, nil)
	req := httptest.NewRequest("GET", "/api/health", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Errorf("status = %d", rec.Code)
	}
}

type captureRunner struct {
	input   pipeline.Input
	ctx     context.Context
	outcome *pipeline.Outcome
}

func (c *captureRunner) Run(ctx context.Context, _ pipeline.Config, input pipeline.Input) (*pipeline.Outcome, error) {
	c.ctx = ctx
	c.input = input
	if c.outcome != nil {
		return c.outcome, nil
	}
	return &pipeline.Outcome{
		SessionID: "s1",
		MessageID: "m1",
		Content:   "ok",
	}, nil
}

type erringStreamFinalizer struct{}

func (e erringStreamFinalizer) FinalizeStream(_ context.Context, _ *pipeline.Outcome, _ string) error {
	return core.NewError(core.ErrGuardExhausted, "stream finalization rejected empty assistant content")
}

func (e erringStreamFinalizer) FailStream(_ context.Context, _ *pipeline.Outcome, _ error) {}

func TestAgentMessageIncludesModelShiftNotice(t *testing.T) {
	runner := &captureRunner{outcome: &pipeline.Outcome{
		SessionID:          "s1",
		MessageID:          "m1",
		TurnID:             "t1",
		Content:            "ok",
		Model:              "ollama/qwen32b-tq",
		ModelShiftFrom:     "openrouter/openai/gpt-4o-mini",
		ModelShiftTo:       "ollama/qwen32b-tq",
		ModelShiftWarning:  "Model switched from openrouter/openai/gpt-4o-mini to ollama/qwen32b-tq; routing evidence expects lower behavioral fitness.",
		ModelShiftDegraded: true,
	}}
	handler := AgentMessage(runner, "Duncan")

	body, err := json.Marshal(map[string]any{"content": "test"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var resp agentMessageResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.ModelShiftFrom != "openrouter/openai/gpt-4o-mini" || resp.ModelShiftTo != "ollama/qwen32b-tq" {
		t.Fatalf("model shift = %q -> %q", resp.ModelShiftFrom, resp.ModelShiftTo)
	}
	if !resp.ModelShiftDegraded {
		t.Fatal("expected degraded model shift")
	}
	if resp.ModelShiftWarning == "" {
		t.Fatal("expected model shift warning")
	}
}

type errorRunner struct {
	err error
}

func (e *errorRunner) Run(_ context.Context, _ pipeline.Config, _ pipeline.Input) (*pipeline.Outcome, error) {
	return nil, e.err
}

func TestAgentMessage_PreservesNoEscalate(t *testing.T) {
	runner := &captureRunner{}
	handler := AgentMessage(runner, "Duncan")

	body, err := json.Marshal(map[string]any{
		"content":     "test",
		"no_cache":    true,
		"no_escalate": true,
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if !runner.input.NoEscalate {
		t.Fatal("expected NoEscalate to reach pipeline input")
	}
}

func TestAgentMessage_ForwardsCanonicalContentParts(t *testing.T) {
	runner := &captureRunner{}
	handler := AgentMessage(runner, "Duncan")

	parts := []llm.ContentPart{
		llm.TextPart("review this"),
		{
			Type:       llm.ContentPartImageURL,
			URL:        "https://example.com/diagram.png",
			Source:     llm.SourceUpload,
			Provenance: llm.ProvenanceUserSupplied,
			Consent:    llm.ConsentGranted,
			Retention:  llm.RetentionEphemeral,
		},
	}
	body, err := json.Marshal(map[string]any{"content_parts": parts, "channel": "web"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if runner.input.Content != "" {
		t.Fatalf("route must not invent content before pipeline projection, got %q", runner.input.Content)
	}
	if runner.input.Platform != "web" {
		t.Fatalf("platform = %q, want web", runner.input.Platform)
	}
	if len(runner.input.ContentParts) != len(parts) {
		t.Fatalf("content parts = %d, want %d", len(runner.input.ContentParts), len(parts))
	}
	if runner.input.ContentParts[1].URL != parts[1].URL || runner.input.ContentParts[1].Retention != llm.RetentionEphemeral {
		t.Fatalf("content parts not forwarded canonically: %#v", runner.input.ContentParts[1])
	}
}

func TestAgentMessageStream_ForwardsCanonicalContentParts(t *testing.T) {
	runner := &captureRunner{}
	svc, err := llm.NewService(llm.ServiceConfig{}, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	handler := AgentMessageStream(runner, svc, "Duncan")

	parts := []llm.ContentPart{
		llm.TextPart("listen to this"),
		{
			Type:       llm.ContentPartAudioRef,
			StorageRef: "media://voice/turn-1",
			MediaType:  llm.MediaTypeAudioWAV,
			Source:     llm.SourceVoice,
			Provenance: llm.ProvenanceUserSupplied,
			Consent:    llm.ConsentGranted,
			Retention:  llm.RetentionEphemeral,
		},
	}
	body, err := json.Marshal(map[string]any{"content_parts": parts})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message/stream", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if runner.input.Content != "" {
		t.Fatalf("stream route must not invent content before pipeline projection, got %q", runner.input.Content)
	}
	if len(runner.input.ContentParts) != len(parts) {
		t.Fatalf("stream content parts = %d, want %d", len(runner.input.ContentParts), len(parts))
	}
	if runner.input.ContentParts[1].StorageRef != parts[1].StorageRef {
		t.Fatalf("stream content part not forwarded canonically: %#v", runner.input.ContentParts[1])
	}
}

func TestAgentMessage_Returns404ForMissingSession(t *testing.T) {
	handler := AgentMessage(&errorRunner{err: core.NewError(core.ErrNotFound, "session not found")}, "Duncan")

	body, err := json.Marshal(map[string]any{
		"content":    "test",
		"session_id": "missing-session",
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusNotFound)
	}
}

func TestAgentMessage_TerminalPipelineFailureReturnsSanitizedResponse(t *testing.T) {
	termErr := pipeline.NewTerminalFailure(
		core.NewError(core.ErrGuardExhausted, "after bounded retries, last reason: raw internal guard detail"),
		turndiag.TurnDiagnosticSummary{
			SessionID:  "s-terminal",
			TurnID:     "t-terminal",
			FinalModel: "ollama/phi4-mini:latest",
		},
		nil,
	)
	handler := AgentMessage(&errorRunner{err: termErr}, "Duncan")

	body, err := json.Marshal(map[string]any{"content": "test"})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp agentMessageResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.SessionID != "s-terminal" || resp.TurnID != "t-terminal" {
		t.Fatalf("terminal ids = %q/%q", resp.SessionID, resp.TurnID)
	}
	if !strings.Contains(resp.Content, "couldn't get an answer we were confident") {
		t.Fatalf("content = %q, want plain platform-voice fallback", resp.Content)
	}
	for _, leaked := range []string{"guard retries exhausted", "bounded retries", "raw internal guard detail"} {
		if strings.Contains(resp.Content, leaked) {
			t.Fatalf("content leaked %q: %q", leaked, resp.Content)
		}
	}
}

func TestAgentMessage_UsesDetachedExecutionTimeoutBudget(t *testing.T) {
	runner := &captureRunner{}
	handler := AgentMessage(runner, "Duncan")

	body, err := json.Marshal(map[string]any{
		"content":              "test",
		"execution_timeout_ms": 180000,
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if runner.ctx == nil {
		t.Fatal("expected runner context to be captured")
	}
	deadline, ok := runner.ctx.Deadline()
	if !ok {
		t.Fatal("expected detached execution timeout deadline")
	}
	remaining := time.Until(deadline)
	if remaining < 175*time.Second || remaining > 180*time.Second {
		t.Fatalf("remaining deadline = %v, want approximately 180s", remaining)
	}
}

func TestAgentMessage_AttachesPerModelCallTimeout(t *testing.T) {
	runner := &captureRunner{}
	handler := AgentMessage(runner, "Duncan")

	body, err := json.Marshal(map[string]any{
		"content":               "test",
		"model_call_timeout_ms": 240000,
	})
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}

	req := httptest.NewRequest("POST", "/api/agent/message", bytes.NewReader(body))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if got := core.ModelCallTimeoutFromCtx(runner.ctx); got != 240*time.Second {
		t.Fatalf("model call timeout = %v, want 240s", got)
	}
	if _, ok := runner.ctx.Deadline(); ok {
		t.Fatal("model call timeout must not create a whole-turn deadline by itself")
	}
}
