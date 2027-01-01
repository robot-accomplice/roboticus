//go:build soak

package pipeline

import (
	"context"
	"testing"

	"roboticus/internal/pipeline/guards"
	"roboticus/internal/session"
	"roboticus/internal/testutil"
)

// answer_fidelity_soak_test.go — the pipeline-side half of the answer-fidelity
// INVERSE soak. See internal/agent/answer_fidelity_soak_test.go for the full
// rationale: a fixed known-correct answer is driven through the real
// post-generation seams and asserted to survive, isolating framework-induced
// fidelity loss from model quality. Deterministic, no model/cloud cost.
//
// This half covers the other two degradation modes at their real seams:
//   - persist-drop: persistAssistantMessage (the single durable-write seam) must
//     land a correct answer byte-identical EVEN when the request context is
//     already cancelled (the v1.2.0 WithoutCancel fix — an SSE client
//     disconnecting the instant the answer rendered must not drop the turn).
//   - guard-overwrite: DefaultGuardChain must pass a correct answer through
//     UNCHANGED — never block, retry, or rewrite it — including answers that
//     look risky but are correct (a URL inside a substantial synthesis, a code
//     fence wrapped in prose).

const soakRounds = 200

// correctAnswers is the persist/guard corpus: substantive, correct model
// answers. Several are deliberately "looks risky but correct" to lock the
// guard-overwrite false positives that once degraded real answers.
func correctAnswers() []string {
	return []string{
		"The deploy is ready: key DEPLOY-7F3A targets eu-west-1 on 2026-06-20 under the 4200 cap.",
		"Summary: SLA-9921 (owner team-atlas, ticket JIRA-4471) holds baseline latency 182; do not regress it.",
		// URL inside a substantial synthesis (the B2 class that once got rewritten to a bare `From <url>`).
		"Based on the report at https://example.com/q3, revenue rose 12 percent to 4.2M while churn fell to 1.8 percent; the board memo should lead with the churn improvement because it de-risks the renewal forecast.",
		// A correct answer that contains a fenced code block but is NOT fenced-only.
		"Here is the fix. The nil deref came from an unchecked map lookup; guard it like this:\n\n```go\nif v, ok := m[k]; ok {\n    use(v)\n}\n```\n\nThat preserves the existing behavior for present keys and avoids the panic for absent ones.",
		// Plain multi-sentence prose with unicode + numbers.
		"Café latency held at 182 ms across all three regions. The p99 stayed under the 250 ms target, so no rollback is needed and the canary can proceed to 25 percent.",
	}
}

// TestAnswerFidelitySoak_PersistSurvivesCancelledContext drives the durable
// persistence seam with an ALREADY-CANCELLED context and asserts the correct
// answer still lands byte-identical. This is the persist-drop regression lock:
// persistAssistantMessage runs on context.WithoutCancel, so a client disconnect
// at render time cannot drop a delivered answer.
func TestAnswerFidelitySoak_PersistSurvivesCancelledContext(t *testing.T) {
	store := testutil.TempStore(t)
	p := &Pipeline{store: store}
	answers := correctAnswers()
	checks, failures := 0, 0

	// session_messages has an FK to sessions(id); seed the parent row once.
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO sessions (id, agent_id, scope_key) VALUES (?, ?, ?)`,
		"soak-persist", "agent", "soak"); err != nil {
		t.Fatalf("seed session row: %v", err)
	}
	sess := session.New("soak-persist", "agent", "Soak")

	for round := 0; round < soakRounds; round++ {
		for i, answer := range answers {
			ctx, cancel := context.WithCancel(context.Background())
			cancel() // disconnect BEFORE the write — the fix must persist anyway.

			id, err := p.persistAssistantMessage(ctx, sess, answer, "soak")
			checks++
			if err != nil {
				failures++
				t.Errorf("[r%d a%d] persist under cancelled ctx returned error: %v", round, i, err)
				continue
			}
			if id == "" {
				failures++
				t.Errorf("[r%d a%d] persist returned empty id (answer dropped)", round, i)
				continue
			}

			var got string
			if err := store.QueryRowContext(context.Background(),
				`SELECT content FROM session_messages WHERE id = ?`, id).Scan(&got); err != nil {
				failures++
				t.Errorf("[r%d a%d] readback failed: %v", round, i, err)
				continue
			}
			checks++
			if got != answer {
				failures++
				t.Errorf("[r%d a%d] persisted answer not byte-identical:\n got=%q\nwant=%q", round, i, got, answer)
			}
		}
	}

	t.Logf("ANSWER-FIDELITY-SOAK persist: rounds=%d answers=%d checks=%d failures=%d", soakRounds, len(answers), checks, failures)
	if failures > 0 {
		t.Fatalf("ANSWER-FIDELITY-SOAK persist: %d/%d checks failed", failures, checks)
	}
}

// TestAnswerFidelitySoak_GuardsDoNotOverwriteCorrectAnswers asserts the default
// guard chain passes every correct answer through UNCHANGED — never blocked,
// retried, or rewritten. ApplyFull seeds Content with the input and only mutates
// it on rewrite/block, so an unchanged answer means Content == input with no
// block/retry.
func TestAnswerFidelitySoak_GuardsDoNotOverwriteCorrectAnswers(t *testing.T) {
	gc := guards.DefaultGuardChain()
	answers := correctAnswers()
	checks, failures := 0, 0

	for round := 0; round < soakRounds; round++ {
		for i, answer := range answers {
			res := gc.ApplyFull(answer)

			checks++
			if res.Blocked {
				failures++
				t.Errorf("[r%d a%d] guard BLOCKED a correct answer: reason=%q answer=%q", round, i, res.BlockReason, answer)
			}
			checks++
			if res.RetryRequested {
				failures++
				t.Errorf("[r%d a%d] guard requested RETRY on a correct answer: reason=%q answer=%q", round, i, res.RetryReason, answer)
			}
			checks++
			if res.Content != answer {
				failures++
				t.Errorf("[r%d a%d] guard REWROTE a correct answer:\n got=%q\nwant=%q\nviolations=%v", round, i, res.Content, answer, res.Violations)
			}
		}
	}

	t.Logf("ANSWER-FIDELITY-SOAK guards: rounds=%d answers=%d checks=%d failures=%d", soakRounds, len(answers), checks, failures)
	if failures > 0 {
		t.Fatalf("ANSWER-FIDELITY-SOAK guards: %d/%d checks failed", failures, checks)
	}
}
