package classify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"testing"

	"roboticus/internal/llm"
)

// sidecarTestDim is the nomic-embed vector width the bundled sidecar returns.
const sidecarTestDim = 768

// The guard, intent and turn classifiers cached their centroids once per
// process. On loyd the first turn after a restart can run before the bundled
// sidecar binds, so the centroids held 128-dim n-gram vectors while every later
// turn embedded with the 768-dim sidecar. Cosine similarity of mismatched widths
// is 0, so every semantic margin read 0 for the rest of the process. Centroids
// must follow the embedder that scores against them.
func TestClassifierCentroids_FollowProviderChange(t *testing.T) {
	ctx := context.Background()
	ec := llm.NewEmbeddingClient(nil) // n-gram floor
	guard := NewGuardSemanticClassifier(ec)
	intent := NewSemanticIntentClassifier(ec)
	turn := NewTurnClassifier(ec)

	guard.Scores(ctx, "I sent the email.")
	intent.Classify(ctx, "what is the weather tomorrow?")
	turn.Classify(ctx, "send the report to Anna")

	ec.BindProvider(llm.SidecarProvider(fakeSidecar(t)), "sidecar-test")

	if got := len(guard.centroidSet(ctx).neutral); got != sidecarTestDim {
		t.Errorf("guard neutral centroid is %d-dim after the sidecar bound, want %d", got, sidecarTestDim)
	}
	for name, c := range intent.centroidSet(ctx) {
		if len(c) != sidecarTestDim {
			t.Errorf("intent centroid %s is %d-dim after the sidecar bound, want %d", name, len(c), sidecarTestDim)
		}
	}
	if got := len(turn.centroidSet(ctx).requiresTool); got != sidecarTestDim {
		t.Errorf("turn requiresTool centroid is %d-dim after the sidecar bound, want %d", got, sidecarTestDim)
	}
}

// fakeSidecar serves one 768-dim vector per input at /v1/embeddings.
func fakeSidecar(t *testing.T) int {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		data := make([]map[string]any, len(req.Input))
		for i := range data {
			v := make([]float64, sidecarTestDim)
			v[i%sidecarTestDim] = 1
			data[i] = map[string]any{"embedding": v}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		t.Fatal(err)
	}
	return port
}
