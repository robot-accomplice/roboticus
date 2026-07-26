package pipeline

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/version"
	"roboticus/testutil"
)

// TestCmdStatus_TellsTheTruth pins the reworked /status truth-telling: the
// reply must surface the build version, the actually-executing model, a NAMED
// tripped breaker (not just a count), the embedder tier, a per-tier memory
// active/stale split, and delegation planned/completed counts. Each of these
// is a degradation a bare "online, looks fine" status would have hidden.
func TestCmdStatus_TellsTheTruth(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()

	// Executing model (distinct from configured primary).
	pipe := New(PipelineDeps{Store: store})
	dr := NewTurnDiagnosticsRecorder("sess-x", "turn-x", "telegram")
	dr.RecordEvent("model_attempt_finished", "ok", "ok", "ok", nil)
	dr.SetSummaryField("final_provider", "bundled-llama.cpp")
	dr.SetSummaryField("final_model", "bundled-local")
	pipe.storeTurnDiagnostics(ctx, dr)

	// Memory: one active + one stale row in each lifecycle-tracked tier.
	mustExec(t, store, `INSERT INTO episodic_memory (id, classification, content, memory_state) VALUES
		('e1','obs','live','active'), ('e2','obs','old','stale')`)
	mustExec(t, store, `INSERT INTO semantic_memory (id, category, key, value, memory_state) VALUES
		('s1','cat','k1','v1','active'), ('s2','cat','k2','v2','pruned')`)

	// Delegations: 2 planned, 1 completed.
	mustExec(t, store, `INSERT INTO agent_delegation_outcomes (id, parent_task_id, subagent_id, status) VALUES
		('d1','p1','sub','completed'), ('d2','p1','sub','planned')`)

	// Two providers, one breaker force-open by name.
	svc, err := llm.NewService(llm.ServiceConfig{
		Providers: []llm.Provider{
			{Name: "moonshot", URL: "http://127.0.0.1:1", Format: llm.FormatOpenAI},
			{Name: "deepseek", URL: "http://127.0.0.1:2", Format: llm.FormatOpenAI},
		},
		Primary: "moonshot",
	}, store)
	if err != nil {
		t.Fatalf("build service: %v", err)
	}
	if err := svc.ForceOpenBreaker("moonshot"); err != nil {
		t.Fatalf("force open breaker: %v", err)
	}

	handler := NewBotCommandHandler(svc, store)
	session := NewSession("s1", "agent1", "Duncan")
	result, matched := handler.TryHandle(ctx, "/status", session)
	if !matched {
		t.Fatal("/status should match")
	}
	got := result.Content

	wantSubstrings := []string{
		"**Duncan** ✅ online",                         // beautified header + name + liveness
		"v" + version.Version,                         // build version
		"bundled-llama.cpp/bundled-local (executing)", // truth: real executing route
		"moonshot OPEN",                               // truth: NAMED tripped breaker
		"breakers 1/2 closed",                         // truth: health ratio always shown
		"embedder ngram-fallback",                     // truth: degraded embedder tier (nil client)
		"episodic 1 (1 stale)",                        // truth: memory active/stale split
		"semantic 1 (1 stale)",                        // truth: memory active/stale split
		"delegations 2 planned/1 completed",           // truth: delegation health
	}
	for _, want := range wantSubstrings {
		if !strings.Contains(got, want) {
			t.Errorf("status missing %q\n--- full status ---\n%s", want, got)
		}
	}

	// Format lock (operator's 3x-reported ask): each section is a heading on its own
	// line followed by bulleted facts, never heading+value crammed on one line.
	if !strings.Contains(got, "\n**Model**\n- ") {
		t.Errorf("Model must be a heading line followed by bullets; got:\n%s", got)
	}
	if !strings.Contains(got, "- bundled-llama.cpp/bundled-local (executing)") {
		t.Errorf("the executing route must render as a bullet; got:\n%s", got)
	}
	if strings.Contains(got, "**Model**  ") {
		t.Errorf("regression: heading+value still on one line; got:\n%s", got)
	}
}

// cleanExecModelName renders the bundled runtime's absolute GGUF path (stored as
// final_model) as a clean model name so /status shows "Qwen3-...-Q4_K_M", not
// "bundled-llama.cpp//home/.../Qwen3-...gguf". A plain model id must pass through
// unchanged — in particular a provider/model id like "ollama/phi4" must NOT be
// mistaken for a path and stripped to its basename.
func TestCleanExecModelName(t *testing.T) {
	cases := map[string]string{
		"/home/jon/.roboticus/embedder/Qwen3-30B-A3B-Instruct-2507-Q4_K_M.gguf": "Qwen3-30B-A3B-Instruct-2507-Q4_K_M",
		"model.gguf":    "model",         // relative .gguf still cleaned
		"deepseek-chat": "deepseek-chat", // plain id: passthrough
		"bundled-local": "bundled-local", // plain id: passthrough
		"ollama/phi4":   "ollama/phi4",   // provider/model id (not a path): NOT mangled
	}
	for in, want := range cases {
		if got := cleanExecModelName(in); got != want {
			t.Errorf("cleanExecModelName(%q) = %q, want %q", in, got, want)
		}
	}
}

func mustExec(t *testing.T, store *db.Store, query string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(), query); err != nil {
		t.Fatalf("seed (%s): %v", query, err)
	}
}

// TestLatestExecutedModel_ReturnsLastExecutedRoute pins the /status fix
// (status-model-line-config-vs-executing): the Model line must be able to report
// the model that ACTUALLY executed the route, distinct from the configured
// primary. Recorded prod defect: /status showed deepseek (configured/stale)
// while the live route was bundled-llama.cpp/bundled-local.
func TestLatestExecutedModel_ReturnsLastExecutedRoute(t *testing.T) {
	store := testutil.TempStore(t)
	pipe := New(PipelineDeps{Store: store})

	dr := NewTurnDiagnosticsRecorder("sess-x", "turn-x", "telegram")
	dr.RecordEvent("model_attempt_finished", "ok", "ok", "ok", nil)
	dr.SetSummaryField("final_provider", "bundled-llama.cpp")
	dr.SetSummaryField("final_model", "bundled-local")
	pipe.storeTurnDiagnostics(context.Background(), dr)

	provider, model := latestExecutedModel(context.Background(), store)
	if provider != "bundled-llama.cpp" || model != "bundled-local" {
		t.Fatalf("latestExecutedModel = %q/%q, want bundled-llama.cpp/bundled-local", provider, model)
	}
}

// TestLatestExecutedModel_EmptyBeforeAnyTurn pins the no-data path: before any
// turn executes, the executing line is omitted rather than fabricated.
func TestLatestExecutedModel_EmptyBeforeAnyTurn(t *testing.T) {
	store := testutil.TempStore(t)
	if p, m := latestExecutedModel(context.Background(), store); p != "" || m != "" {
		t.Fatalf("expected empty executing model before any turn, got %q/%q", p, m)
	}
}
