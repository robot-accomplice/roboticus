package models

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"roboticus/internal/core"
)

// TestVerifyExerciseServedModels guards the exercise preflight: a run whose local label is not
// the served file must stop before rows exist, and a matching run must print what will answer so
// the operator sees wanted vs served at the start of every run.
func TestVerifyExerciseServedModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"k2-horizon-1b-q8.gguf"}]}`))
	}))
	t.Cleanup(srv.Close)
	cfg := &core.Config{Providers: map[string]core.ProviderConfig{
		"local-chat": {URL: srv.URL, Format: "openai", IsLocal: true},
	}}

	var out bytes.Buffer
	ok := []exerciseModelPlan{{Model: "local-chat/k2-horizon-1b-q8"}}
	if err := verifyExerciseServedModels(context.Background(), &out, cfg, ok); err != nil {
		t.Fatalf("matching label must pass: %v", err)
	}
	if !strings.Contains(out.String(), "wanted local-chat/k2-horizon-1b-q8, served k2-horizon-1b-q8.gguf") {
		t.Fatalf("preflight must print wanted vs served, got %q", out.String())
	}

	bad := []exerciseModelPlan{{Model: "local-chat/gemma-4-12b-it-q4"}}
	if err := verifyExerciseServedModels(context.Background(), &out, cfg, bad); err == nil {
		t.Fatal("a label the server is not serving must stop the run")
	}
}
