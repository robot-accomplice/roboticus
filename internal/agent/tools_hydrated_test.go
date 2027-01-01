package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"roboticus/internal/llm"
)

// Rule 14 (future-me ABORT finding): a request_tools hydration must leave a recorded
// trail — requested / loaded / unknown — so a later capability-denial is traceable to
// a hydration attempt from recorded state instead of being a guess. The
// discover->hydrate chain was previously invisible to turn_diagnostics.
func TestBuildRequestToolsHook_RecordsHydration(t *testing.T) {
	reg := NewToolRegistry()
	reg.Register(&testTool{}) // Name() == "echo"
	session := NewSession("sess-hydrate", "agent-1", "TestBot")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	loaded, unknown := buildRequestToolsHook(ctx, session, reg, nil)([]string{"echo", "no_such_tool_xyz"})

	if len(loaded) != 1 || loaded[0] != "echo" {
		t.Fatalf("a registered tool must load; got loaded=%v", loaded)
	}
	if len(unknown) != 1 || unknown[0] != "no_such_tool_xyz" {
		t.Fatalf("an unregistered name must be unknown; got unknown=%v", unknown)
	}

	var ev *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "tools_hydrated" {
			ev = &obs.events[i]
		}
	}
	if ev == nil {
		t.Fatal("a hydration must record a tools_hydrated event so the chain is provable from recorded state")
	}
	if got, _ := ev.details["loaded"].([]string); len(got) != 1 || got[0] != "echo" {
		t.Fatalf("the event must record the loaded names; got details=%v", ev.details)
	}
	if got, _ := ev.details["unknown"].([]string); len(got) != 1 || got[0] != "no_such_tool_xyz" {
		t.Fatalf("the event must record the unknown names; got details=%v", ev.details)
	}
}

// KOP-199: when the model passes an invented capability description to request_tools
// (e.g. "web-interaction-method"), buildRequestToolsHook resolves it semantically via
// the embedder and hydrates the best matching tool in the same step.
func TestBuildRequestToolsHook_ResolvesUnknownNameSemantically(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{{"index": 0, "embedding": []float32{1, 0, 0}}},
		})
	}))
	defer srv.Close()
	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name: "fixed", URL: srv.URL, Format: llm.FormatOpenAI,
		EmbeddingPath: "/v1/embeddings", EmbeddingModel: "m", IsLocal: true,
	})

	reg := NewToolRegistry()
	reg.Register(&namedTestTool{name: "http_fetch"})
	reg.Register(&namedTestTool{name: "read_file"})
	for _, d := range reg.Descriptors() {
		if d.Name == "http_fetch" {
			d.Embedding = []float32{1, 0, 0}
		} else {
			d.Embedding = []float32{0, 1, 0}
		}
	}

	session := NewSession("sess-hydrate-sem", "agent-1", "TestBot")
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	loaded, unknown := buildRequestToolsHook(ctx, session, reg, ec)([]string{"web-interaction-method"})
	if len(unknown) != 0 {
		t.Fatalf("expected semantic resolution with 0 unknown, got unknown=%v", unknown)
	}
	if len(loaded) != 1 || loaded[0] != "http_fetch" {
		t.Fatalf("expected http_fetch hydrated semantically, got loaded=%v", loaded)
	}
	var ev *observerEvent
	for i := range obs.events {
		if obs.events[i].eventType == "tools_hydrated" {
			ev = &obs.events[i]
		}
	}
	if ev == nil {
		t.Fatal("expected tools_hydrated event")
	}
	resolved, _ := ev.details["semantic_resolved"].(map[string]string)
	if resolved["web-interaction-method"] != "http_fetch" {
		t.Fatalf("expected semantic_resolved[web-interaction-method]=http_fetch, got %v", ev.details)
	}
}
