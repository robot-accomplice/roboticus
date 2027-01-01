package botcmd

import (
	"context"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/testutil"
)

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
	mustExec(t, store, `INSERT INTO turn_diagnostics (id, turn_id, final_provider, final_model)
		VALUES ('d1', 'turn-x', 'bundled-llama.cpp', 'bundled-local')`)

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
