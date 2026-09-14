package daemon

import (
	"os"
	"strings"
	"testing"
)

// phaseChannels must construct the DeliveryQueue BEFORE it normalises stranded rows,
// and the reason is invisible at the call site: the constructor is also the reader.
// NewDeliveryQueue -> recoverFromStore consumes one attempt for every row still marked
// in_flight, which is the only thing that stops a send that crashed mid-flight from
// being redelivered on every boot. recoverStrandedDeliveries rewrites exactly those
// rows to pending, so running it first erases the evidence the reader needs.
//
// v1.6.0 had this order right. It was inverted a day after that tag by e707b787, a
// refactor that extracted the statement into its own method, and nothing failed,
// because the two lines are adjacent, either order compiles, and no behavioural test
// covers the crash path. This test is the thing that would have failed.
//
// It reads source rather than exercising the daemon because the defect IS the textual
// order of two statements: a test that boots a daemon would be slower, flakier, and no
// more specific about what regressed.
func TestPhaseChannels_ConstructsTheQueueBeforeRecoveringStrandedRows(t *testing.T) {
	src, err := os.ReadFile("daemon_build.go")
	if err != nil {
		t.Fatalf("read daemon_build.go: %v", err)
	}
	body := string(src)

	const (
		construct = "channel.NewDeliveryQueue(b.store)"
		recover   = "b.recoverStrandedDeliveries()"
	)
	ci := strings.Index(body, construct)
	ri := strings.Index(body, recover)
	if ci < 0 || ri < 0 {
		t.Fatalf("phaseChannels no longer contains the two statements this test pins "+
			"(construct found=%v, recover found=%v); if the delivery queue moved, move this "+
			"test with it rather than deleting it", ci >= 0, ri >= 0)
	}
	if ri < ci {
		t.Error("recoverStrandedDeliveries runs BEFORE the DeliveryQueue is constructed. " +
			"The UPDATE rewrites in_flight rows to pending, so recoverFromStore can no longer " +
			"tell a crashed send from an ordinary pending one, never consumes an attempt, and " +
			"the message is redelivered on every daemon start until a human notices.")
	}
}
