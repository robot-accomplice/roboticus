package daemon

import (
	"fmt"
	"strings"
	"testing"

	"roboticus/internal/agency"
)

// TestStandingBlock_OperatorTextDescribesBlockAndReason proves the operator
// notification is intelligible rather than the generic outcome fallback: it
// must name the standing condition, the cycle count, and the policy reason that
// blocked the proposal, so the one signal that exposes a dead scheduler is
// actually readable.
func TestStandingBlock_OperatorTextDescribesBlockAndReason(t *testing.T) {
	dec := agency.Decision{
		CandidateID: "queue_scheduler_job",
		Scope:       "scheduler",
		ActionClass: "scheduler_admin",
		Disposition: agency.DispositionBlocked,
		Reason:      "candidate action class is not allowed",
		Summary:     "catch up starved cron job",
	}

	text := agencyOutcomeOperatorText(dec, agencyStandingBlockOutcome, dec.Reason)

	for _, want := range []string{
		dec.Summary,
		dec.Reason,
		fmt.Sprintf("%d", agency.StandingBlockThreshold),
	} {
		if !strings.Contains(text, want) {
			t.Fatalf("operator text %q must contain %q", text, want)
		}
	}
}
