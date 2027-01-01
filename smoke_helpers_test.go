// Code organization: test file split by responsibility (~500-line cap).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// smokeEnv bundles the shared smoke-test fixtures: a live httptest server backed
// by a temp store, mock LLM, and a real pipeline. The server is torn down via
// t.Cleanup, so callers never close it explicitly.
type smokeEnv struct {
	store  *db.Store
	pipe   *pipeline.Pipeline
	base   string
	client *http.Client
}

// newSmokeEnv boots a full API server against a temp DB with a mock LLM and a
// canned tool executor, exactly mirroring the original TestLiveSmokeTest setup.
func newSmokeEnv(t *testing.T) *smokeEnv {
	t.Helper()
	store := testutil.TempStore(t)

	// Mock LLM that returns a fixed response.
	mockLLM := testutil.MockLLMServer(t, func(body map[string]any) (int, any) {
		return 200, map[string]any{
			"id":    "chatcmpl-test",
			"model": "test-model",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":    "assistant",
					"content": "Hello from Roboticus!",
				},
				"finish_reason": "stop",
			}},
			"usage": map[string]any{
				"prompt_tokens":     10,
				"completion_tokens": 5,
				"total_tokens":      15,
			},
		}
	})

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{
			Name:       "mock",
			URL:        mockLLM.URL,
			Format:     llm.FormatOpenAI,
			IsLocal:    true,
			ChatPath:   "/v1/chat/completions",
			AuthHeader: "Bearer",
		}},
		Primary: "mock/test-model",
	}, store)
	if err != nil {
		t.Fatalf("llm service: %v", err)
	}

	injection := agent.NewInjectionDetector()
	pipe := pipeline.New(pipeline.PipelineDeps{
		Store:     store,
		LLM:       llmSvc,
		Injection: injection,
		Executor:  &smokeExecutor{},
	})

	cfgVal := core.DefaultConfig()
	cfg := &cfgVal
	eventBus := api.NewEventBus(64)

	state := &api.AppState{
		Store:    store,
		Pipeline: pipe,
		LLM:      llmSvc,
		Config:   cfg,
		EventBus: eventBus,
	}

	srv := api.NewServer(context.Background(), api.DefaultServerConfig(), state)
	ts := httptest.NewServer(srv.Handler)
	t.Cleanup(ts.Close)

	return &smokeEnv{
		store:  store,
		pipe:   pipe,
		base:   ts.URL,
		client: ts.Client(),
	}
}

// smokeExecutor is a minimal pipeline.ToolExecutor for the smoke test.
// Returns a canned response to avoid LLM confidence escalation issues with mock providers.
type smokeExecutor struct{}

func (s *smokeExecutor) RunLoop(_ context.Context, session *session.Session) (string, int, error) {
	content := "Hello from Roboticus!"
	session.AddAssistantMessage(content, nil)
	return content, 1, nil
}

// --- helpers ---

func get(t *testing.T, c *http.Client, url string) *http.Response {
	t.Helper()
	resp, err := c.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	return resp
}

func post(t *testing.T, c *http.Client, url string, body map[string]any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := c.Post(url, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}
	return resp
}

func assertStatus(t *testing.T, resp *http.Response, want int) {
	t.Helper()
	if resp.StatusCode != want {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("status %d, want %d — body: %s", resp.StatusCode, want, string(b))
	}
}

func readJSON(t *testing.T, resp *http.Response) map[string]any {
	t.Helper()
	defer func() { _ = resp.Body.Close() }()
	var data map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		t.Fatalf("decode JSON: %v", err)
	}
	return data
}

func truncate(v any, n int) string {
	s := fmt.Sprintf("%v", v)
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

// echoTool is a minimal Tool implementation for MCP registry testing.
type echoTool struct{}

func (e *echoTool) Name() string                     { return "echo" }
func (e *echoTool) Description() string              { return "test echo tool" }
func (e *echoTool) Risk() agenttools.RiskLevel       { return agenttools.RiskSafe }
func (e *echoTool) ParameterSchema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (e *echoTool) Execute(_ context.Context, params string, _ *agenttools.Context) (*agenttools.Result, error) {
	return &agenttools.Result{Output: params}, nil
}
