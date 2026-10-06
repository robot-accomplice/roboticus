//go:build soak

package agent

import (
	"context"
	"strings"
	"testing"

	"kopos/internal/compaction"
	"kopos/internal/llm"
)

// answer_fidelity_soak_test.go — the agent-side half of the answer-fidelity
// INVERSE soak.
//
// A normal behavioral soak VARIES the prompt and checks the answer, so it
// measures the MODEL. This inverts it: it FIXES a known-correct answer and
// asserts the FRAMEWORK preserves it through the real post-generation seams.
// That isolates the answer-fidelity defect class (the framework discards,
// corrupts, or degrades a correct model answer — an identified v1.2.0 defect
// class) from model quality, and it is deterministic and free (no model/cloud
// round-trip, so it never burns provider tokens).
//
// This half covers two of the four degradation modes at their real seams:
//   - compaction-corruption: the runtime compaction digest + live consumption
//     splice (compaction.Engine.Compact -> consumeDigest, the path turned on by
//     default in v1.3.0) must carry every load-bearing fact the engine preserved
//     AND keep the recent correct answer verbatim.
//   - raw-tool-noise / answer-replacement: Loop.finalizeContent must return a
//     correct non-empty answer UNCHANGED, and when it must synthesize it must
//     emit readable evidence, never raw machine noise.
//
// The pipeline-side half (persist-drop, guard-overwrite) lives in
// internal/pipeline/answer_fidelity_soak_test.go.

// soakRounds is the sustained-repetition count. The battery is deterministic, so
// repetition guards against order/accumulated-state regressions (and gives the
// run its "soak" character) cheaply rather than chasing nondeterminism.
const soakRounds = 200

// fidelityCase is one known-correct answer plus the load-bearing facts an older
// window established that MUST survive the framework round-trip. answer is
// verbatim-correct model output. facts are single, unambiguous load-bearing
// tokens (ids, ips, dates, versions, emails) — the canonical classes the
// compaction engine must treat as wheat.
type fidelityCase struct {
	name   string
	older  []llm.Message
	facts  []string
	answer string
}

func fidelityCorpus() []fidelityCase {
	return []fidelityCase{
		{
			name: "deploy_facts",
			older: []llm.Message{
				{Role: "user", Content: "Set the deploy key to DEPLOY-7F3A and the budget cap to 4200 for region eu-west-1. This matters a lot for the rollout planning we keep coming back to."},
				{Role: "assistant", Content: "Understood. Recorded deploy key DEPLOY-7F3A, budget cap 4200, region eu-west-1. I will use these for the rollout and not exceed the cap, and I will keep them in mind throughout."},
				{Role: "user", Content: "Also the rollout window is 2026-06-20. Thanks for tracking all of this carefully as we go."},
				{Role: "assistant", Content: "Noted: rollout window 2026-06-20. Everything is queued behind the 4200 cap in eu-west-1 under key DEPLOY-7F3A."},
			},
			facts:  []string{"DEPLOY-7F3A", "4200", "eu-west-1", "2026-06-20"},
			answer: "Rollout is ready: deploy key DEPLOY-7F3A targets eu-west-1 on 2026-06-20, held under the 4200 budget cap.",
		},
		{
			name: "metrics_facts",
			older: []llm.Message{
				{Role: "user", Content: "Baseline latency is 182 and the SLA id is SLA-9921. Please remember these as the reference point for everything that follows in this conversation."},
				{Role: "assistant", Content: "Recorded baseline latency 182 and SLA id SLA-9921. I will compare new builds against these and flag any regression against the reference."},
				{Role: "user", Content: "The owner is team-atlas and the ticket is JIRA-4471. Appreciate you keeping the thread organized while we work."},
				{Role: "assistant", Content: "Owner team-atlas, ticket JIRA-4471, linked to SLA-9921 with baseline latency 182."},
			},
			facts:  []string{"SLA-9921", "team-atlas", "JIRA-4471", "182"},
			answer: "Summary: SLA-9921 (owner team-atlas, ticket JIRA-4471) holds baseline latency 182; the new build must not regress it.",
		},
		{
			name: "address_facts",
			older: []llm.Message{
				{Role: "user", Content: "The server is at 192.168.1.50 port 8443, fingerprint AB12-CD34, admin alice@example.com. Keep these handy because we will reference the connection repeatedly."},
				{Role: "assistant", Content: "Recorded server 192.168.1.50 port 8443, fingerprint AB12-CD34, admin alice@example.com. I will use exactly these connection details whenever we return to this."},
				{Role: "user", Content: "Use config v1.3.0 for the connection. Thanks again for the careful bookkeeping throughout this session."},
				{Role: "assistant", Content: "Config v1.3.0 against 192.168.1.50 port 8443, fingerprint AB12-CD34, admin alice@example.com."},
			},
			facts:  []string{"192.168.1.50", "8443", "AB12-CD34", "alice@example.com", "v1.3.0"},
			answer: "Connection plan: reach 192.168.1.50 port 8443 (fingerprint AB12-CD34) as alice@example.com using config v1.3.0.",
		},
	}
}

func soakJoinContent(msgs []llm.Message) string {
	var sb strings.Builder
	for _, m := range msgs {
		sb.WriteString(m.Content)
		sb.WriteString("\n")
	}
	return sb.String()
}

// TestAnswerFidelitySoak_CompactionPreservesCorrectAnswer drives the live
// runtime compaction path the agent now uses by default: compact the older
// window into a proof-backed digest, then consume that digest the way
// BuildRequest does (consumeDigest with coverage = len(older), matching what the
// runner records). It asserts the splice carries every load-bearing token the
// engine preserved AND keeps the recent correct answer verbatim — the direct
// regression lock for the v1.3.0 digest cutover degrading a correct answer.
func TestAnswerFidelitySoak_CompactionPreservesCorrectAnswer(t *testing.T) {
	engine := compaction.NewEngine(nil)
	corpus := fidelityCorpus()
	ctx := context.Background()
	checks, failures := 0, 0

	for round := 0; round < soakRounds; round++ {
		for _, c := range corpus {
			recentTail := []llm.Message{
				{Role: "user", Content: "Give me the final summary."},
				{Role: "assistant", Content: c.answer},
			}
			full := append(append([]llm.Message{}, c.older...), recentTail...)

			digest, err := engine.Compact(ctx, c.older, 1024)
			if err != nil {
				t.Fatalf("[%s r%d] Compact: %v", c.name, round, err)
			}

			checks++
			if !digest.Proof.AllPreserved {
				failures++
				t.Errorf("[%s r%d] engine proof violated: AllPreserved=false missing=%v", c.name, round, digest.Proof.Missing)
			}

			boundaryFP := compaction.MessageFingerprint(full[len(c.older)-1])
			consumed, ok := consumeDigest(full, digest.Messages, len(c.older), boundaryFP)
			if !ok {
				failures++
				t.Errorf("[%s r%d] consumeDigest fell back (ok=false) on a valid coverage boundary", c.name, round)
				continue
			}
			joined := soakJoinContent(consumed)

			// The splice must carry through every token the engine deemed
			// load-bearing (this is the direct test of consumeDigest fidelity).
			for _, lb := range digest.Proof.LoadBearing {
				checks++
				if !strings.Contains(joined, lb) {
					failures++
					t.Errorf("[%s r%d] engine-preserved load-bearing token %q lost in the consume splice", c.name, round, lb)
				}
			}
			// And the curated real-world facts must survive end to end (this
			// proves the corpus actually exercises load-bearing detection rather
			// than passing vacuously).
			for _, fact := range c.facts {
				checks++
				if !strings.Contains(joined, fact) {
					failures++
					t.Errorf("[%s r%d] load-bearing fact %q lost through compaction+consume", c.name, round, fact)
				}
			}
			// The recent correct answer is in the verbatim tail and must be
			// untouched.
			checks++
			if !strings.Contains(joined, c.answer) {
				failures++
				t.Errorf("[%s r%d] recent correct answer not preserved verbatim through consume", c.name, round)
			}
		}
	}

	t.Logf("ANSWER-FIDELITY-SOAK compaction: rounds=%d cases=%d checks=%d failures=%d", soakRounds, len(corpus), checks, failures)
	if failures > 0 {
		t.Fatalf("ANSWER-FIDELITY-SOAK compaction: %d/%d checks failed", failures, checks)
	}
}

// TestAnswerFidelitySoak_FinalizePreservesCorrectAnswer asserts the terminal
// selection seam never degrades a correct answer: a non-empty correct answer is
// returned UNCHANGED, and when the terminal content is raw machine noise the
// framework synthesizes readable tool evidence instead of shipping the noise.
func TestAnswerFidelitySoak_FinalizePreservesCorrectAnswer(t *testing.T) {
	loop := NewLoop(DefaultLoopConfig(), LoopDeps{DraftJudge: answersEverything()})
	corpus := fidelityCorpus()
	checks, failures := 0, 0

	for round := 0; round < soakRounds; round++ {
		for _, c := range corpus {
			sess := NewSession("soak", "agent", "Soak")
			sess.AddUserMessage("Give me the final summary.")
			sess.AddAssistantMessage(c.answer, nil)

			got := loop.finalizeContent(context.Background(), sess)
			checks++
			if got != c.answer {
				failures++
				t.Errorf("[%s r%d] finalizeContent altered a correct answer:\n got=%q\nwant=%q", c.name, round, got, c.answer)
			}
		}
	}

	// Raw-tool-noise mode has TWO halves and this pins both, because they pull in
	// opposite directions and a test that covers one reads as an argument against
	// the other.
	//
	// The fixture originally named "web_read", which is not a registered tool: it
	// exists in the tree only as the OperationClass VALUE OperationWebRead. That was
	// harmless until 59688d5d made synthesis fail closed on an unclassified tool, at
	// which point this case started failing with "dropped the readable tool evidence"
	// while the product was doing exactly what that commit intended. A stale fixture
	// that reads as a product bug is worse than no fixture, so the classified half now
	// names a real tool and the unclassified half asserts the refusal on purpose.
	const noise = "### Ran Playwright code\n```\nawait page.click()\n```\n- generic [ref=e2]"

	// Half 1 -- CLASSIFIED tool: readable evidence behind a noise terminal must
	// surface as synthesis, and the noise must never ship. http_fetch classifies as
	// OperationWebRead, so it survives the filter chain on its merits.
	sess := NewSession("soak", "agent", "Soak")
	sess.AddUserMessage("What is the capital of France?")
	sess.AddToolResult("c1", "http_fetch", "The capital of France is Paris.", false)
	sess.AddAssistantMessage(noise, nil)
	got := loop.finalizeContent(context.Background(), sess)
	checks++
	if strings.Contains(got, "ref=e2") || strings.Contains(got, "Ran Playwright") {
		failures++
		t.Errorf("finalizeContent shipped raw tool noise as the answer: %q", got)
	}
	checks++
	if !strings.Contains(got, "Paris") {
		failures++
		t.Errorf("finalizeContent dropped a CLASSIFIED tool's readable evidence: %q", got)
	}

	// Half 2 -- UNCLASSIFIED tool: contributes nothing, so the turn reports its
	// limitation honestly instead of joining output it cannot vouch for. This is the
	// get_tool_list shape: an unclassified sibling whose output was concatenated into
	// a user's answer. Asserting the fallback BY VALUE means loosening the rule to
	// fail open breaks this test rather than silently widening what can be shipped.
	unclass := NewSession("soak", "agent", "Soak")
	unclass.AddUserMessage("What is the capital of France?")
	unclass.AddToolResult("c1", "tool_that_is_not_classified", "The capital of France is Paris.", false)
	unclass.AddAssistantMessage(noise, nil)
	gotUnclass := loop.finalizeContent(context.Background(), unclass)
	checks++
	if strings.Contains(gotUnclass, "Paris") {
		failures++
		t.Errorf("an UNCLASSIFIED tool's output was synthesized into the answer; "+
			"fail-closed classification is what stops the agent shipping its own machinery: %q", gotUnclass)
	}
	checks++
	if gotUnclass != unsynthesizableEvidenceFallback {
		failures++
		t.Errorf("an unsynthesizable turn must report its limitation verbatim, not improvise:\n got=%q\nwant=%q",
			gotUnclass, unsynthesizableEvidenceFallback)
	}

	t.Logf("ANSWER-FIDELITY-SOAK finalize: rounds=%d checks=%d failures=%d", soakRounds, checks, failures)
	if failures > 0 {
		t.Fatalf("ANSWER-FIDELITY-SOAK finalize: %d/%d checks failed", failures, checks)
	}
}
