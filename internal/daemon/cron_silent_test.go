package daemon

import (
	"errors"
	"strings"
	"testing"

	"roboticus/internal/schedule"
)

// EA-R22: an inbox check that found nothing must not message the principal every 15 minutes. The
// quiet outcome is not delivered, and the worker is told it was quiet so it records a quiet run.
func TestDeliverCronOutcome_SilentQuietRunDeliversNothing(t *testing.T) {
	dq, store := cronDeliveryQueue(t)
	job := cronJob("occ-1")
	job.Silent = true

	err := deliverCronOutcome(dq, job, "  "+schedule.QuietReply+"\n")

	if !errors.Is(err, schedule.ErrQuietRun) {
		t.Fatalf("err = %v, want ErrQuietRun", err)
	}
	if keys := queuedKeys(t, store); len(keys) != 0 {
		t.Fatalf("a quiet run was delivered: %v", keys)
	}
}

// A silent check that found something is a finding: it must reach the principal. Silence applies
// to "nothing to report" only.
func TestDeliverCronOutcome_SilentRunWithFindingIsDelivered(t *testing.T) {
	dq, store := cronDeliveryQueue(t)
	job := cronJob("occ-1")
	job.Silent = true

	if err := deliverCronOutcome(dq, job, "The board chair replied about Thursday."); err != nil {
		t.Fatal(err)
	}
	if keys := queuedKeys(t, store); len(keys) != 1 {
		t.Fatalf("a finding from a silent run was not delivered: %v", keys)
	}
}

// Jobs that existed before KOP-297 are not silent. Their output goes out as before, even if it
// happens to read QUIET_RUN.
func TestDeliverCronOutcome_NonSilentJobUnchanged(t *testing.T) {
	dq, store := cronDeliveryQueue(t)
	if err := deliverCronOutcome(dq, cronJob("occ-1"), schedule.QuietReply); err != nil {
		t.Fatal(err)
	}
	if keys := queuedKeys(t, store); len(keys) != 1 {
		t.Fatalf("a non-silent job's output was suppressed: %v", keys)
	}
}

// The agent can only answer QUIET_RUN if it is told to. A silent job's prompt carries the exact
// reply; a normal job's prompt is unchanged.
func TestCronPrompt_SilentJobCarriesQuietInstruction(t *testing.T) {
	if got := cronPrompt(&schedule.CronJob{Silent: true}, "check inbox"); !strings.HasPrefix(got, "check inbox") || !strings.Contains(got, schedule.QuietReply) {
		t.Fatalf("silent prompt = %q", got)
	}
	if got := cronPrompt(&schedule.CronJob{}, "check inbox"); got != "check inbox" {
		t.Fatalf("non-silent prompt changed: %q", got)
	}
}
