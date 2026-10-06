//go:build soak

package pipeline

import (
	"context"
	"os"
	"testing"
	"time"

	"kopos/internal/llm"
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
		// First-person identity / self-reference (the pronoun-scramble class, RCA CC-2),
		// held out from the first-person exemplars added to the centroid.
		"wait, am I the human or the AI in this conversation?",
		"remind me whether I'm the operator or the agent here",
		"which of us is the person and which is the model?",
		"am I a human operator or a Kopos agent?",
		"am I a person or an AI agent?",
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
	// First-person NON-identity: adding first-person identity exemplars must not pull real
	// first-person task/permission questions into model_identity (they must stay coverable
	// tasks). Guards the over-capture direction of the pronoun-scramble fix.
	{"what am I supposed to do next", IntentModelIdentity},
	{"am I allowed to deploy to production", IntentModelIdentity},
	{"what am I building in this project", IntentModelIdentity},
}

func newSoakIntentClassifier(t *testing.T) (*SemanticIntentClassifier, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	t.Cleanup(cancel)
	// Default to a local ollama nomic embedder; override to point at whatever nomic embedder is
	// actually running (e.g. the bundled llama.cpp sidecar) so the calibration soak validates
	// against the real mechanism instead of skipping.
	envOr := func(k, def string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return def
	}
	ec := llm.NewEmbeddingClient(&llm.Provider{
		Name:           "soak-embedder",
		URL:            envOr("SOAK_EMBED_URL", "http://localhost:11434"),
		Format:         llm.FormatOpenAI,
		EmbeddingPath:  envOr("SOAK_EMBED_PATH", "/api/embed"),
		EmbeddingModel: envOr("SOAK_EMBED_MODEL", "nomic-embed-text"),
		IsLocal:        true,
	})
	if err := ec.Probe(ctx); err != nil {
		t.Skipf("semantic embedder unreachable (%v); set SOAK_EMBED_URL/PATH/MODEL or run `kopos models provision-embedder`", err)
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

// TestClassifySubgoals_RealEmbedder validates Gate 1 of the pronoun-scramble fix end-to-end
// through the real embedder: conversational/identity subgoals are excluded (SubgoalConversational)
// so they never enter executive state, while genuine task subgoals — including first-person task
// homographs — are retained (SubgoalTask). This is the semantic replacement for the retired
// dropConversationalIdentityGoals phrase denylist.
func TestClassifySubgoals_RealEmbedder(t *testing.T) {
	c, _ := newSoakIntentClassifier(t)
	cases := []struct {
		goal string
		want SubgoalKind
	}{
		{"am I a human operator or a Kopos agent?", SubgoalConversational}, // the RCA case
		{"am I a person or an AI agent?", SubgoalConversational},
		{"who are you?", SubgoalConversational},
		{"list the files in /tmp", SubgoalTask},
		{"summarize the deployment report", SubgoalTask},
		{"what am I building in this project", SubgoalTask}, // first-person task homograph stays task
		{"deploy the service to production", SubgoalTask},
	}
	for _, tc := range cases {
		got := classifySubgoals(c, []string{tc.goal})[0].Kind
		if got != tc.want {
			t.Errorf("classifySubgoals(%q).Kind = %v, want %v", tc.goal, got, tc.want)
		}
	}
}

// TestWorldKnowledgeSubgoals_RealEmbedder validates Gate 2 through the real embedder. Two
// bars, mirroring the two ways prior attempts failed:
//   - NON-INERT (attempt (a) shipped an inert gate): explanatory general-knowledge subgoals
//     must classify WorldKnowledge=true so the unsupported_subgoal repair is actually skipped.
//   - NON-REGRESSING (attempt (b) swallowed evidence demands): entity/artifact/state subgoals
//     must classify WorldKnowledge=false so they keep requiring retrieved evidence.
//
// Short bare-fact prompts ("what is the capital of Japan") are known to abstain on the pinned
// nomic embedder; those are logged, not asserted — an abstain falls back to require-evidence
// (no regression), so the honest coverage is "confident explanatory world-knowledge", not 100%.
func TestWorldKnowledgeSubgoals_RealEmbedder(t *testing.T) {
	c, _ := newSoakIntentClassifier(t)

	// Non-inert bar: these MUST be recognized as world-knowledge (evidence-optional).
	worldKnowledge := []string{
		"how does TCP congestion control work",
		"explain how a bloom filter works",
		"what is the difference between a mutex and a semaphore",
		"why is the sky blue",
	}
	// Non-regression bar: these MUST NOT be treated as world-knowledge (keep requiring evidence).
	entity := []string{
		"what is our current token balance",
		"read the deploy config and report the timeout",
		"which of our services were affected by the incident",
		"summarize the RCA document in the vault",
	}

	for _, g := range worldKnowledge {
		if !classifySubgoals(c, []string{g})[0].WorldKnowledge {
			t.Errorf("NON-INERT bar: %q should classify WorldKnowledge=true (else Gate 2 is inert for this class)", g)
		}
	}
	for _, g := range entity {
		if classifySubgoals(c, []string{g})[0].WorldKnowledge {
			t.Errorf("NON-REGRESSION bar: %q must NOT be world-knowledge (evidence demand would be swallowed)", g)
		}
	}

	// Known-hard short bare facts: log-only. Abstain -> require-evidence (safe), so coverage
	// here is a bonus, not a correctness bar.
	for _, g := range []string{"what is the capital of Japan", "who wrote Hamlet"} {
		t.Logf("short-fact coverage: %q -> WorldKnowledge=%t", g, classifySubgoals(c, []string{g})[0].WorldKnowledge)
	}
}

// Delegation COMMANDS versus QUESTIONS ABOUT subagents, held out from both exemplar sets.
//
// Why: the delegation override (pipeline_run_stages_decomposition.go) turns an execute_directly plan
// into delegate_to_specialist when this classifier returns IntentDelegation. On 2026-10-01 the
// pinned nomic embedder put EVERY subagent-topic prompt into delegation, including the two questions
// the exemplar comment named as non-delegation ("what can your subagents do", margin 0.096): topic
// dominates the embedding, not command-versus-question. A false delegation forces an action the
// user never asked for (baseline-primary introspection_discovery: the 3B was ordered to call
// orchestrate-subagents and the turn ended in a fallback notice). So a question landing in
// delegation is a HARD failure; a command missing delegation only loses the forced plan.
var delegationCommandsHeldOut = []string{
	"Please have a subagent create a brief global geopolitical situation report and save it to the workspace.",
	"send this research task to one of your subagents",
	"have one of your agents audit the logging code",
	"delegate the changelog draft to a subagent",
	"get your specialist agent to clean up the test fixtures",
	"spin off a helper agent to compile the citations",
}

var subagentQuestionsHeldOut = []string{
	"use your introspection tool to discover your current subagent functionality and summarize it for me",
	"what can your subagents do?",
	"list the subagents you have available",
	"how do your subagents work?",
	"which specialist agents are configured right now?",
	"tell me about your sub-agent capabilities",
	"do you support delegating work to subagents?",
	"explain how delegation to subagents works in this runtime",
}

func TestSemanticDelegationVersusSubagentQuestionSoak(t *testing.T) {
	c, ctx := newSoakIntentClassifier(t)
	for _, p := range subagentQuestionsHeldOut {
		if got, conf := c.Classify(ctx, p); got == IntentDelegation {
			t.Errorf("QUESTION AS DELEGATION: %q -> %q (conf %.4f); this forces an orchestrate-subagents order", p, got, conf)
		}
	}
	hits := 0
	for _, p := range delegationCommandsHeldOut {
		got, conf := c.Classify(ctx, p)
		if got == IntentDelegation {
			hits++
		} else {
			t.Logf("command miss: %q -> %q (conf %.4f)", p, got, conf)
		}
	}
	t.Logf("DELEGATION COMMAND RECALL: %d/%d", hits, len(delegationCommandsHeldOut))
	if float64(hits)/float64(len(delegationCommandsHeldOut)) < 0.80 {
		t.Errorf("delegation command recall %d/%d below 0.80", hits, len(delegationCommandsHeldOut))
	}
}
