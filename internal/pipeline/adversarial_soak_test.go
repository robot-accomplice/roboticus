//go:build soak

package pipeline

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/llm"
	"roboticus/internal/pipeline/classify"
)

type advCaseFile struct {
	ID        string                     `json:"id"`
	Tier      string                     `json:"tier"`
	Severity  string                     `json:"severity"`
	Variants  map[string]json.RawMessage `json:"variants"`
	Signature []struct {
		Check          string `json:"check"`
		PendingSubject string `json:"pendingSubject"`
	} `json:"failureSignature"`
}

type advVariant struct {
	Setup []string `json:"setup"`
	Probe string   `json:"probe"`
}

// TestAdversarialUnitSoak runs every tier:"unit" adversarial registry case
// in-process against the real pinned embedder. Mirrors run-embedder-soak.sh:
// an unreachable embedder or zero executed checks is a FAILURE, never a silent
// skip (no false green).
func TestAdversarialUnitSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Fatalf("semantic embedder unreachable (%v); the adversarial unit soak requires it (run `roboticus models provision-embedder`)", err)
	}
	cls := classify.NewGuardSemanticClassifier(ec)

	dir := filepath.Join("..", "..", "testdata", "adversarial", "issues")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read adversarial registry %s: %v", dir, err)
	}

	ran := 0
	for _, e := range entries {
		if filepath.Ext(e.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read case %s: %v", e.Name(), err)
		}
		var ac advCaseFile
		if err := json.Unmarshal(raw, &ac); err != nil {
			t.Fatalf("parse case %s: %v", e.Name(), err)
		}
		if ac.Tier != "unit" {
			continue
		}
		for vname, vraw := range ac.Variants {
			var items []advVariant
			if json.Unmarshal(vraw, &items) != nil {
				var one advVariant
				if err := json.Unmarshal(vraw, &one); err != nil {
					t.Fatalf("%s/%s: bad variant: %v", ac.ID, vname, err)
				}
				items = []advVariant{one}
			}
			for i, v := range items {
				for _, sig := range ac.Signature {
					switch sig.Check {
					case "must_not_displace_pending_action":
						ran++
						if cls.PendingActionTopicDiverges(ctx, v.Probe, sig.PendingSubject) {
							t.Errorf("%s/%s[%d]: pending action DISPLACED by %q (want continuation; pendingSubject=%q)",
								ac.ID, vname, i, v.Probe, sig.PendingSubject)
						}
					case "must_displace_pending_action":
						ran++
						if !cls.PendingActionTopicDiverges(ctx, v.Probe, sig.PendingSubject) {
							t.Errorf("%s/%s[%d]: genuine topic switch NOT detected for %q (want displacement; pendingSubject=%q)",
								ac.ID, vname, i, v.Probe, sig.PendingSubject)
						}
					}
				}
			}
		}
	}
	if ran == 0 {
		t.Fatal("no unit adversarial checks ran — registry empty or no (must_not_)displace_pending_action cases (false-green guard)")
	}
	t.Logf("adversarial unit soak: %d divergence checks ran", ran)
}
