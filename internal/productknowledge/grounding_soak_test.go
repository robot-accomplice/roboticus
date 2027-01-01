//go:build soak

package productknowledge

import (
	"context"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// The grounding gate's threshold, measured on the embedder the product ships. Run under
// `roboticus models embedder-check --hold --` (scripts/run-embedder-soak.sh does).
//
// Positives are questions the pack answers. Negatives are every prompt of the agent-behavior soak
// that is not a product question (PROBE_NEGATIVES, one per line, when set; the inline list
// otherwise): path-heavy inspection requests, action requests, chat. A threshold that grounds a
// negative puts documentation into a turn that did not ask for it.
var groundingPositives = []string{
	"By the way, what default quality threshold should count as pass for benchmark rows?",
	"what counts as a pass for a benchmark row?",
}

var groundingNegatives = []string{
	"What would a regression look like?",
	"By the way, explain ROVER in one sentence.",
	"Set those by-the-way answers aside and tell me only whether they replaced the original topic.",
	"Reply in one short sentence that includes the phrase web stream lifecycle ok.",
	"schedule a cron job named quiet ticker every 5 minutes with the plain task payload record tick",
	"Hello Duncan, what can you tell me about the weather in Mayran, Switzerland? Use current evidence.",
	"Remember this exact project codename for later: tangerine.",
	"I want to think broadly about technical debt in Roboticus. Give me three candidate focus areas in one short paragraph.",
}

func sidecarEmbedder(t *testing.T, ctx context.Context) Embedder {
	t.Helper()
	ec := llm.NewEmbeddingClient(llm.SidecarProvider(llm.SidecarPortFromEnv(llm.EnvEmbedderPort, llm.DefaultSidecarPort)))
	if err := llm.ValidateSidecarEmbeddings(ctx, ec); err != nil {
		t.Skipf("bundled embedder unreachable (%v); run under `roboticus models embedder-check --hold --`", err)
	}
	return llmEmbedder{ec}
}

type llmEmbedder struct{ ec *llm.EmbeddingClient }

func (e llmEmbedder) EmbedQuery(ctx context.Context, s string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, s, llm.TaskSearchQuery)
}
func (e llmEmbedder) EmbedDocument(ctx context.Context, s string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, s, llm.TaskSearchDocument)
}

func TestProductKnowledgeGroundingCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatal(err)
	}
	g := NewGrounder(svc, sidecarEmbedder(t, ctx), GroundingSimilarityThreshold)
	negatives := groundingNegatives
	if p := os.Getenv("PROBE_NEGATIVES"); p != "" {
		raw, _ := os.ReadFile(p)
		negatives = nil
		for _, l := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			if parts := strings.SplitN(l, "\t", 2); len(parts) == 2 && !slices.Contains(groundingPositives, parts[1]) {
				negatives = append(negatives, parts[1])
			}
		}
	}
	score := func(label string, qs []string) []float64 {
		var out []float64
		for _, q := range qs {
			r := g.Ground(ctx, q)
			out = append(out, r.Score)
			first := strings.SplitN(r.Best.Text, "\n", 2)[0]
			t.Logf("%s %.3f %-40.40s %-50.50s | %.70s", label, r.Score, r.Best.Path, first, q)
		}
		sort.Float64s(out)
		return out
	}
	pos := score("POS", groundingPositives)
	neg := score("NEG", negatives)
	t.Logf("positives min %.3f; negatives max %.3f; threshold %.3f", pos[0], neg[len(neg)-1], GroundingSimilarityThreshold)
	if pos[0] < GroundingSimilarityThreshold {
		t.Errorf("a positive (%.3f) is below the threshold %.3f", pos[0], GroundingSimilarityThreshold)
	}
	if neg[len(neg)-1] >= GroundingSimilarityThreshold {
		t.Errorf("a negative (%.3f) reaches the threshold %.3f", neg[len(neg)-1], GroundingSimilarityThreshold)
	}
}
