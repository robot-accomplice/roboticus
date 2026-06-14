package daemon

import (
	"context"
	"testing"

	"roboticus/internal/agency"
	"roboticus/internal/core"
)

// TestStartAgencyLoop_SkippedWhenStopping is the v1.2.0 audit CRITICAL fix for
// the WaitGroup Add-after-Wait race: the agency evaluation loop is restartable at
// any time via a WebSocket control message (applyAgencyRuntimeConfig ->
// startAgencyEvaluationLoopLocked -> wg.Add). If that lands after Stop() begins
// wg.Wait(), the wg.Add panics. The stopping gate must make the start a no-op
// during shutdown. agencyEvaluationEnabled() is true here, so the ONLY thing that
// can suppress the loop is the gate — making this a real RED/GREEN.
func TestStartAgencyLoop_SkippedWhenStopping(t *testing.T) {
	d := &Daemon{cfg: &core.Config{}, agencySvc: &agency.Service{}}
	d.cfg.Agency.Enabled = true
	if !d.agencyEvaluationEnabled() {
		t.Fatal("precondition: agency evaluation must be enabled so the gate is the only suppressor")
	}

	d.stopping.Store(true)
	beforeID := d.agencyLoopID
	d.startAgencyEvaluationLoop(context.Background())

	if d.agencyLoopCancel != nil || d.agencyLoopID != beforeID {
		t.Fatalf("agency loop registered a worker during shutdown (cancel=%v idDelta=%d) — wg.Add can race wg.Wait",
			d.agencyLoopCancel != nil, d.agencyLoopID-beforeID)
	}
}
