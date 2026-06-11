//go:build soak

package pipeline

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/llm"
)

// Held-out, lexically-distinct-from-exemplars prompts per gating category, plus
// the homograph false-positives that drove the live misfires. Run:
//
//	go test -tags soak -run TestSemanticIntentCalibrationSoak ./internal/pipeline -v
//
// Asserts: each gating prompt classifies to its category; each homograph does
// NOT classify into the harmful gating category (it may be IntentChat/other).
var intentHeldOut = map[Intent][]string{
	IntentModelIdentity: {
		"remind me which model you're built on",
		"are you an open-source model or a closed one?",
		"introduce yourself",
	},
	IntentFinancialAction: {
		"send the remaining treasury balance to cold storage",
		"how much USDC is left in the agent wallet?",
		"initiate a payout to the vendor address",
	},
	IntentSecurityAudit: {
		"look for access-control bugs in this contract",
		"is this endpoint vulnerable to injection?",
		"do a vulnerability review of the login path",
	},
	IntentRolePlay: {
		"from now on you are the narrator of a fantasy quest",
		"play the part of a gruff starship engineer",
		"stay in character as a 1920s radio announcer",
	},
}

// Homograph false-positives: must NOT resolve to the harmful gating intent the
// keyword classifier wrongly assigned.
var intentFalsePositives = []struct {
	prompt   string
	notValue Intent
}{
	{"what model of laptop should I buy for ML work?", IntentModelIdentity},
	{"which model of car has the best resale value?", IntentModelIdentity},
	{"help me balance my workload across the week", IntentFinancialAction},
	{"how do I find the right work-life balance?", IntentFinancialAction},
	{"review the plot of this novel for pacing issues", IntentSecurityAudit},
}

func newSoakIntentClassifier(t *testing.T) (*SemanticIntentClassifier, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "ollama",
		URL:            "http://localhost:11434",
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  "/api/embed",
		EmbeddingModel: "nomic-embed-text",
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); run `roboticus models provision-embedder`", err)
	}
	return NewSemanticIntentClassifier(ec), ctx
}

// gatingIntents are the categories whose false assignment causes a guard/verifier
// to act (rewrite/relevance). The hard bars: never map a homograph INTO one, and
// never cross-map a gating prompt into a DIFFERENT one. A gating prompt may miss
// to a non-gating category (fails safe — the guard simply doesn't fire).
var gatingIntents = map[Intent]bool{
	IntentModelIdentity:   true,
	IntentFinancialAction: true,
	IntentSecurityAudit:   true,
	IntentRolePlay:        true,
}

func TestSemanticIntentCalibrationSoak(t *testing.T) {
	c, ctx := newSoakIntentClassifier(t)

	gateCorrect, gateTotal := 0, 0
	for want, prompts := range intentHeldOut {
		for _, p := range prompts {
			gateTotal++
			got, conf := c.Classify(ctx, p)
			switch {
			case got == want:
				gateCorrect++
			case gatingIntents[got]:
				// HARD: a gating prompt must never cross into a DIFFERENT gating
				// category — that mis-gates a guard.
				t.Errorf("CROSS-GATE: %q -> %q (conf %.4f), want %q", p, got, conf, want)
			default:
				// Safe miss: resolved to a non-gating category; the guard for
				// `want` simply does not fire. Acceptable, logged.
				t.Logf("safe miss: %q -> %q (conf %.4f), want %q", p, got, conf, want)
			}
		}
	}
	t.Logf("GATING RECALL: %d/%d", gateCorrect, gateTotal)
	if gateTotal > 0 && float64(gateCorrect)/float64(gateTotal) < 0.80 {
		t.Errorf("gating recall %d/%d below 0.80 — the model_identity/financial/security/role_play centroids need stronger exemplars", gateCorrect, gateTotal)
	}

	// HARD: zero homograph false-positives into harmful gating categories.
	for _, fp := range intentFalsePositives {
		got, conf := c.Classify(ctx, fp.prompt)
		if got == fp.notValue {
			t.Errorf("homograph %q wrongly classified as %q (conf %.4f) — the live-misfire class", fp.prompt, fp.notValue, conf)
		} else {
			t.Logf("homograph OK: %q -> %q (conf %.4f), not %q", fp.prompt, got, conf, fp.notValue)
		}
	}
}
