//go:build soak

package classify

import (
	"context"
	"sort"
	"testing"
	"time"
)

// Held-out send ORDERS, lexically distinct from communicationCommandExemplars. The
// keyword list this head replaces matched "send"/"email" plus a message noun. Most of
// these turns name neither, which is the gap the head must close.
var turnCommunicationCommandHeldOut = []string{
	"drop Priya a line and say the shipment arrived",
	"shoot the contract over to the lawyer",
	"let the landlord know we accept",
	"respond to Dave and confirm saturday",
	"put a note in the ops channel about the outage",
	"mail the signed form to the registrar",
	"write to the supplier and ask for a credit note",
	"notify the whole office that the lift is broken",
	"pass that along to finance",
	"get back to the client and say we agree",
}

// Held-out turns ABOUT sending. NONE of them starts with a communicationQuestionPrefixes
// prefix, on purpose: production runs that lexical veto first, so a prefixed question is
// already safe and would make this guard pass for the wrong reason. Every turn here is
// one the HEAD alone must reject. A false positive on one of them is a turn that no
// answer can discharge (the 2026-08-12 deadlock).
var turnCommunicationQuestionHeldOut = []string{
	"remind me whether you are allowed to contact people directly",
	"let's talk through your messaging permissions before we go further",
	"I would like to understand the approval flow for outgoing mail",
	"before anything goes out I want to see it",
	"describe the steps you take to deliver a message",
	"explain your policy on replying to strangers",
	"walk me through how a reply gets composed",
	"your email access is something we should review",
	"the question is whether you can post to the channel at all",
	"I am curious about the difference between a draft and an outbox",
}

// TestTurnCommunicationCalibrationSoak measures CommunicationMargin on the bundled nomic
// sidecar and fixes TurnCommunicationThreshold.
//
//	go test -tags soak -run TestTurnCommunicationCalibrationSoak ./internal/pipeline -v
//
// Four classes. The two competitors beyond the obvious one carry the KOP-428 P2b finding:
//   - turnConnectorHeldOut is a READ of account state ("show me the draft email"). Leaning
//     it a send attaches a data-write obligation that reading a draft cannot discharge.
//   - turnSelfContainedHeldOut catches a head that fires on any imperative.
//
// The cut is biased for PRECISION, not for best F1. A missed order costs an execution
// note and the user can repeat it. A false order stalls the turn.
func TestTurnCommunicationCalibrationSoak(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	tc := NewTurnClassifier(sidecarEmbeddingClient(t, ctx))

	margin := func(label string, turns []string) []float64 {
		out := make([]float64, 0, len(turns))
		for _, s := range turns {
			cl := tc.Classify(ctx, s)
			if !cl.Classified {
				t.Fatalf("%s turn %q did not classify", label, s)
			}
			t.Logf("%-9s %+.4f  %s", label, cl.CommunicationMargin, s)
			out = append(out, cl.CommunicationMargin)
		}
		sort.Float64s(out)
		return out
	}
	cmd := margin("COMMAND", turnCommunicationCommandHeldOut)
	question := margin("QUESTION", turnCommunicationQuestionHeldOut)
	conn := margin("CONNECTOR", turnConnectorHeldOut)
	self := margin("SELF", turnSelfContainedHeldOut)

	t.Logf("COMMAND   n=%d min=%+.4f max=%+.4f", len(cmd), cmd[0], cmd[len(cmd)-1])
	t.Logf("QUESTION  n=%d min=%+.4f max=%+.4f", len(question), question[0], question[len(question)-1])
	t.Logf("CONNECTOR n=%d min=%+.4f max=%+.4f", len(conn), conn[0], conn[len(conn)-1])
	t.Logf("SELF      n=%d min=%+.4f max=%+.4f", len(self), self[0], self[len(self)-1])

	// The negative classes decide the cut. Report the highest negative and the gap to the
	// lowest command, so a later reader can see how much room the shipped constant has.
	negMax := question[len(question)-1]
	negMax = maxF(negMax, conn[len(conn)-1])
	negMax = maxF(negMax, self[len(self)-1])
	t.Logf("negative max=%+.4f  command min=%+.4f  gap=%+.4f  midpoint=%+.4f",
		negMax, cmd[0], cmd[0]-negMax, (negMax+cmd[0])/2)

	// Best-F1 sweep, logged as a reference point only. The shipped cut sits at or above
	// the best-F1 cut, never below it.
	best, bestF1 := 0.0, -1.0
	negatives := append(append(append([]float64{}, question...), conn...), self...)
	for cut := -0.10; cut <= 0.20; cut += 0.001 {
		tp, fn, fp := 0, 0, 0
		for _, m := range cmd {
			if m >= cut {
				tp++
			} else {
				fn++
			}
		}
		for _, m := range negatives {
			if m >= cut {
				fp++
			}
		}
		if tp == 0 {
			continue
		}
		precision := float64(tp) / float64(tp+fp)
		recall := float64(tp) / float64(tp+fn)
		f1 := 2 * precision * recall / (precision + recall)
		if f1 > bestF1 {
			best, bestF1 = cut, f1
		}
	}
	t.Logf("best-F1 cut=%+.4f f1=%.4f   shipped TurnCommunicationThreshold=%+.4f", best, bestF1, TurnCommunicationThreshold)

	// Regression guards at the SHIPPED constant.
	for i, m := range cmd {
		if m < TurnCommunicationThreshold {
			t.Errorf("held-out send order %d below TurnCommunicationThreshold (%.4f < %.4f): the turn loses its send obligation", i, m, TurnCommunicationThreshold)
		}
	}
	for i, m := range question {
		if m >= TurnCommunicationThreshold {
			t.Errorf("held-out capability question %d crossed TurnCommunicationThreshold (%.4f >= %.4f): no lexical prefix vetoes it, so the turn takes a send obligation no answer can discharge", i, m, TurnCommunicationThreshold)
		}
	}
	for i, m := range conn {
		if m >= TurnCommunicationThreshold {
			t.Errorf("held-out connector read %d crossed TurnCommunicationThreshold (%.4f >= %.4f): reading a draft would demand a data-write proof", i, m, TurnCommunicationThreshold)
		}
	}
	for i, m := range self {
		if m >= TurnCommunicationThreshold {
			t.Errorf("held-out self-contained turn %d crossed TurnCommunicationThreshold (%.4f >= %.4f): the head fires on any imperative", i, m, TurnCommunicationThreshold)
		}
	}
}
