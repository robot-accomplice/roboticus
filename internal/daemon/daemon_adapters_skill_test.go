// Code organization: test file split by responsibility (~500-line cap).
package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	"roboticus/internal/agent/skills"
	"roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	"roboticus/internal/session"
	"roboticus/testutil"
	"strings"
	"testing"
	"time"
)

// ---------------------------------------------------------------------------
// ingestorAdapter
// ---------------------------------------------------------------------------

func TestIngestorAdapter_IngestTurn(t *testing.T) {
	store := testutil.TempStore(t)
	mgr := memory.NewManager(memory.Config{
		TotalTokenBudget: 2048,
		Budgets: memory.TierBudget{
			Working:  0.4,
			Episodic: 0.2,
			Semantic: 0.2,
		},
	}, store)
	a := &ingestorAdapter{m: mgr}

	sess := session.New("s1", "agent1", "TestBot")
	sess.AddUserMessage("test message")

	// Should not panic.
	a.IngestTurn(context.Background(), sess)
}

// ---------------------------------------------------------------------------
// buildParams (skillAdapter)
// ---------------------------------------------------------------------------

func TestBuildParams_EmptyDefaults(t *testing.T) {
	a := &skillAdapter{}
	result := a.buildParams(nil, "user input", "prev output")
	if result != "user input" {
		t.Errorf("expected user input passthrough, got: %s", result)
	}
}

func TestBuildParams_WithSubstitution(t *testing.T) {
	a := &skillAdapter{}
	defaults := map[string]string{
		"message": "{{input}}",
		"context": "{{previous}}",
		"static":  "fixed-value",
	}

	result := a.buildParams(defaults, "hello world", "prior data")

	var parsed map[string]string
	if err := json.Unmarshal([]byte(result), &parsed); err != nil {
		t.Fatalf("should return valid JSON: %v", err)
	}
	if parsed["message"] != "hello world" {
		t.Errorf("message = %q, want %q", parsed["message"], "hello world")
	}
	if parsed["context"] != "prior data" {
		t.Errorf("context = %q, want %q", parsed["context"], "prior data")
	}
	if parsed["static"] != "fixed-value" {
		t.Errorf("static = %q, want %q", parsed["static"], "fixed-value")
	}
}

func TestBuildParams_NoTemplateVars(t *testing.T) {
	a := &skillAdapter{}
	defaults := map[string]string{
		"key": "value",
	}

	result := a.buildParams(defaults, "input", "prev")
	var parsed map[string]string
	if err := json.Unmarshal([]byte(result), &parsed); err != nil {
		t.Fatalf("parse: %v", err)
	}
	if parsed["key"] != "value" {
		t.Errorf("expected static value, got %q", parsed["key"])
	}
}

// ---------------------------------------------------------------------------
// skillAdapter.TryMatch
// ---------------------------------------------------------------------------

func TestSkillAdapter_TryMatch_NoMatch(t *testing.T) {
	matcher := skills.NewMatcher(nil)
	a := &skillAdapter{matcher: matcher}

	sess := session.New("s1", "a1", "Bot")
	result := a.TryMatch(context.Background(), sess, "random input")
	if result != nil {
		t.Error("expected nil for no match")
	}
}

func TestSkillAdapter_TryMatch_StructuredSkill_ToolChainShortCircuits(t *testing.T) {
	// Structured (tool-chain) skills KEEP their short-circuit behavior: they run
	// tools and return real results, they do not replace the model with canned
	// prose. So a matched structured skill must return an Outcome (not Guidance).
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:     "echo-skill",
			Triggers: skills.Trigger{Keywords: []string{"echoskill"}},
			Priority: 1,
			ToolChain: []skills.ToolChainStep{
				{ToolName: "echo", Params: map[string]string{"message": "step1"}},
			},
		},
	}
	matcher := skills.NewMatcher([]*skills.Skill{skill})
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	a := &skillAdapter{matcher: matcher, tools: reg}

	sess := session.New("s1", "a1", "Bot")
	disp := a.TryMatch(context.Background(), sess, "run echoskill")
	if disp == nil || disp.Outcome == nil {
		t.Fatal("structured skill must short-circuit with an Outcome")
	}
	if disp.Guidance != "" {
		t.Errorf("structured skill must not produce steering guidance, got %q", disp.Guidance)
	}
	if disp.Outcome.Content != "step1" {
		t.Errorf("content = %q, want %q", disp.Outcome.Content, "step1")
	}
}

func TestSkillAdapter_TryMatch_InstructionSkill_SteersNeverReplaces(t *testing.T) {
	// Design north-star: an instruction skill must STEER the model, never replace
	// its answer with canned text. So a matched instruction skill must NOT return
	// an Outcome (which would short-circuit inference and emit the body verbatim);
	// it must carry the body as Guidance for prompt injection.
	skill := &skills.Skill{
		Type: skills.Instruction,
		Manifest: skills.Manifest{
			Name:     "greeting",
			Triggers: skills.Trigger{Keywords: []string{"greeting"}},
			Priority: 1,
		},
		Body: "Hi there! I'm a skill response.",
	}
	matcher := skills.NewMatcher([]*skills.Skill{skill})
	a := &skillAdapter{matcher: matcher}

	sess := session.New("s1", "a1", "Bot")
	disp := a.TryMatch(context.Background(), sess, "explain the greeting skill")
	if disp == nil {
		t.Fatal("expected dispatch for matched instruction skill")
	}
	if disp.Outcome != nil {
		t.Errorf("instruction skill must not short-circuit with an Outcome, got content %q", disp.Outcome.Content)
	}
	if disp.Guidance != skill.Body {
		t.Errorf("guidance = %q, want %q", disp.Guidance, skill.Body)
	}
}

func TestSkillAdapter_TryMatch_StructuredSkill_NoToolChain(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:      "empty-chain",
			Triggers:  skills.Trigger{Keywords: []string{"structured"}},
			Priority:  1,
			ToolChain: nil,
		},
	}
	matcher := skills.NewMatcher([]*skills.Skill{skill})
	a := &skillAdapter{matcher: matcher, tools: nil}

	sess := session.New("s1", "a1", "Bot")
	result := a.TryMatch(context.Background(), sess, "structured command")
	// Should fall through (nil dispatch) because no tool chain.
	if result != nil {
		t.Error("expected nil for structured skill without tool chain")
	}
}

func TestSkillAdapter_TryMatch_StructuredSkill_ToolNotFound(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:     "missing-tool",
			Triggers: skills.Trigger{Keywords: []string{"exec"}},
			Priority: 1,
			ToolChain: []skills.ToolChainStep{
				{ToolName: "nonexistent_tool"},
			},
		},
	}
	matcher := skills.NewMatcher([]*skills.Skill{skill})
	reg := agent.NewToolRegistry()
	a := &skillAdapter{matcher: matcher, tools: reg}

	sess := session.New("s1", "a1", "Bot")
	result := a.TryMatch(context.Background(), sess, "exec this")
	if result == nil || result.Outcome == nil {
		t.Fatal("expected error outcome")
	}
	if !strings.Contains(result.Outcome.Content, "not found") {
		t.Errorf("expected 'not found' in content, got: %s", result.Outcome.Content)
	}
}

func TestSkillAdapter_TryMatch_StructuredSkill_Success(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:     "echo-skill",
			Triggers: skills.Trigger{Keywords: []string{"do echo"}},
			Priority: 1,
			ToolChain: []skills.ToolChainStep{
				{ToolName: "echo", Params: map[string]string{"message": "{{input}}"}},
			},
		},
	}
	matcher := skills.NewMatcher([]*skills.Skill{skill})
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	a := &skillAdapter{matcher: matcher, tools: reg}

	sess := session.New("s1", "a1", "Bot")
	result := a.TryMatch(context.Background(), sess, "do echo please")
	if result == nil || result.Outcome == nil {
		t.Fatal("expected outcome")
	}
	// The echo tool echoes back its input; the buildParams will set message to user input.
	// But since buildParams produces JSON and echo tool expects JSON with "message" key,
	// it should successfully extract and echo.
	if result.Outcome.SessionID != "s1" {
		t.Errorf("sessionID = %q", result.Outcome.SessionID)
	}
}

func TestSkillAdapter_TryMatch_MultiStepChain(t *testing.T) {
	skill := &skills.Skill{
		Type: skills.Structured,
		Manifest: skills.Manifest{
			Name:     "multi-step",
			Triggers: skills.Trigger{Keywords: []string{"multistep"}},
			Priority: 1,
			ToolChain: []skills.ToolChainStep{
				{ToolName: "echo", Params: map[string]string{"message": "step1"}},
				{ToolName: "echo", Params: map[string]string{"message": "{{previous}}"}},
			},
		},
	}
	matcher := skills.NewMatcher([]*skills.Skill{skill})
	reg := agent.NewToolRegistry()
	reg.Register(&tools.EchoTool{})
	a := &skillAdapter{matcher: matcher, tools: reg}

	sess := session.New("s1", "a1", "Bot")
	result := a.TryMatch(context.Background(), sess, "run multistep")
	if result == nil || result.Outcome == nil {
		t.Fatal("expected outcome")
	}
	// Step 2 should echo the output of step 1 ("step1").
	if result.Outcome.Content != "step1" {
		t.Errorf("expected chained output 'step1', got: %s", result.Outcome.Content)
	}
}

// ---------------------------------------------------------------------------
// nicknameAdapter.Refine
// ---------------------------------------------------------------------------

func TestNicknameAdapter_Refine_NoUserMessage(t *testing.T) {
	store := testutil.TempStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("LLM should not be called when there's no user message")
		w.WriteHeader(500)
	}))
	defer srv.Close()

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{
			Name:   "test",
			URL:    srv.URL,
			Format: llm.FormatOpenAI,
		}},
		Primary: "test/gpt-test",
	}, store)
	if err != nil {
		t.Fatalf("llm service: %v", err)
	}
	defer llmSvc.Drain(5 * time.Second)

	a := &nicknameAdapter{llm: llmSvc, store: store}
	sess := session.New("s1", "a1", "Bot")
	// No user messages added.
	a.Refine(context.Background(), sess) // should return early
}

func TestNicknameAdapter_Refine_Success(t *testing.T) {
	store := testutil.TempStore(t)

	// Create a session in the DB.
	_, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, created_at) VALUES ('s1', 'a1', datetime('now'))`)
	if err != nil {
		t.Fatalf("insert session: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "Test Title"}},
			},
		})
	}))
	defer srv.Close()

	llmSvc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{
			Name:   "test",
			URL:    srv.URL,
			Format: llm.FormatOpenAI,
		}},
		Primary: "test/gpt-test",
	}, store)
	if err != nil {
		t.Fatalf("llm service: %v", err)
	}
	defer llmSvc.Drain(5 * time.Second)

	a := &nicknameAdapter{llm: llmSvc, store: store}
	sess := session.New("s1", "a1", "Bot")
	sess.AddUserMessage("Tell me about machine learning")

	a.Refine(context.Background(), sess)

	// Verify nickname was updated.
	var nickname string
	row := store.QueryRowContext(context.Background(),
		`SELECT COALESCE(nickname, '') FROM sessions WHERE id = 's1'`)
	if err := row.Scan(&nickname); err != nil {
		t.Fatalf("query nickname: %v", err)
	}
	if nickname != "Test Title" {
		t.Errorf("nickname = %q, want %q", nickname, "Test Title")
	}
}

func TestNicknameAdapter_Refine_LongMessage(t *testing.T) {
	store := testutil.TempStore(t)
	_, _ = store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, created_at) VALUES ('s2', 'a1', datetime('now'))`)

	var receivedSnippet string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		msgs, _ := body["messages"].([]any)
		if len(msgs) >= 2 {
			lastMsg, _ := msgs[len(msgs)-1].(map[string]any)
			receivedSnippet, _ = lastMsg["content"].(string)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": "Short Title"}},
			},
		})
	}))
	defer srv.Close()

	llmSvc, _ := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "test", URL: srv.URL, Format: llm.FormatOpenAI}},
		Primary:   "test/gpt-test",
	}, store)
	defer llmSvc.Drain(5 * time.Second)

	a := &nicknameAdapter{llm: llmSvc, store: store}
	sess := session.New("s2", "a1", "Bot")
	// Add a very long message.
	longMsg := strings.Repeat("a", 500)
	sess.AddUserMessage(longMsg)

	a.Refine(context.Background(), sess)

	// The snippet sent to LLM should be truncated to 200 chars.
	if len(receivedSnippet) > 200 {
		t.Errorf("snippet should be truncated to 200, got %d", len(receivedSnippet))
	}
}

func TestNicknameAdapter_Refine_EmptyResponse(t *testing.T) {
	store := testutil.TempStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": ""}},
			},
		})
	}))
	defer srv.Close()

	llmSvc, _ := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "test", URL: srv.URL, Format: llm.FormatOpenAI}},
		Primary:   "test/gpt-test",
	}, store)
	defer llmSvc.Drain(5 * time.Second)

	a := &nicknameAdapter{llm: llmSvc, store: store}
	sess := session.New("s3", "a1", "Bot")
	sess.AddUserMessage("test")
	a.Refine(context.Background(), sess) // should not panic, empty response discarded
}

func TestNicknameAdapter_Refine_TooLongTitle(t *testing.T) {
	store := testutil.TempStore(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": strings.Repeat("x", 100)}},
			},
		})
	}))
	defer srv.Close()

	llmSvc, _ := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{{Name: "test", URL: srv.URL, Format: llm.FormatOpenAI}},
		Primary:   "test/gpt-test",
	}, store)
	defer llmSvc.Drain(5 * time.Second)

	a := &nicknameAdapter{llm: llmSvc, store: store}
	sess := session.New("s4", "a1", "Bot")
	sess.AddUserMessage("test")
	a.Refine(context.Background(), sess) // title > 60 chars should be discarded
}
