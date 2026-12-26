package daemon

import (
	"context"
	"time"

	"github.com/rs/zerolog/log"
)

// sidecarQuiesceExitTimeout bounds how long a quiesce waits for a stopped sidecar
// to actually exit before proceeding anyway, so a wedged llama-server can't hang
// an upgrade forever. Mirrors chatSidecarStopTimeout's intent.
const sidecarQuiesceExitTimeout = 15 * time.Second

// upgradeQuiesceAutoResume bounds how long bundled sidecars stay quiesced before
// the daemon auto-resumes them on its own. It is the backstop for an `upgrade all`
// that dies between the quiesce and resume control calls (CLI crash/kill/power
// loss mid-extract): without it the embedder would sit on the n-gram floor until
// the next daemon restart. Generous enough to cover a slow extract on a busy host.
const upgradeQuiesceAutoResume = 2 * time.Minute

// sidecarQuiesceRecord notes which bundled llama-server sidecars a quiesce
// stopped, so ResumeBundledSidecars relaunches exactly those and no others.
type sidecarQuiesceRecord struct {
	embedder   bool
	chat       bool
	controller bool
}

// names lists the quiesced sidecars for the control-response payload.
func (r sidecarQuiesceRecord) names() []string {
	var n []string
	if r.embedder {
		n = append(n, "embedder")
	}
	if r.chat {
		n = append(n, "chat")
	}
	if r.controller {
		n = append(n, "controller")
	}
	return n
}

// QuiesceBundledSidecars stops every RUNNING bundled llama-server sidecar
// (embedder + chat + controller) and waits for each to exit, releasing the files it had mapped
// (notably embedder/bin/libomp140.x86_64.dll on Windows, where an open handle
// blocks replacement). It records which were running so ResumeBundledSidecars can
// restore exactly those. A sidecar that is not running is skipped and not
// recorded, so resume never launches a host the operator had disabled.
func (d *Daemon) QuiesceBundledSidecars(ctx context.Context) sidecarQuiesceRecord {
	// Order does not matter for correctness (all must be down before the files are
	// safe to overwrite), and each is waited on.
	embedder := d.stopEmbedderSidecar(ctx)
	chat := d.stopChatSidecar(ctx)
	controller := d.stopControllerSidecar(ctx)
	return sidecarQuiesceRecord{embedder: embedder, chat: chat, controller: controller}
}

// QuiesceForUpgrade is the control-channel entry point `upgrade all` calls before
// replacing the embedder runtime: it stops the bundled sidecars (freeing the
// mapped files), records which were running, and arms an auto-resume safety timer
// so the quiesced state is always eventually undone even if the CLI never sends
// the resume. Returns the set that was quiesced.
func (d *Daemon) QuiesceForUpgrade(ctx context.Context) sidecarQuiesceRecord {
	rec := d.QuiesceBundledSidecars(ctx)
	d.quiesceMu.Lock()
	d.quiesceRec = rec
	if d.quiesceTimer != nil {
		d.quiesceTimer.Stop()
	}
	d.quiesceTimer = time.AfterFunc(upgradeQuiesceAutoResume, func() {
		log.Warn().Dur("after", upgradeQuiesceAutoResume).
			Msg("upgrade quiesce auto-resume: no resume arrived (upgrade CLI likely died mid-extract); relaunching bundled sidecars")
		d.ResumeForUpgrade()
	})
	d.quiesceMu.Unlock()
	return rec
}

// ResumeForUpgrade relaunches the sidecars a prior QuiesceForUpgrade recorded and
// cancels the safety timer. Idempotent: a second call (e.g. the CLI resume racing
// the auto-resume timer) finds an empty record and does nothing.
func (d *Daemon) ResumeForUpgrade() {
	d.quiesceMu.Lock()
	rec := d.quiesceRec
	d.quiesceRec = sidecarQuiesceRecord{}
	if d.quiesceTimer != nil {
		d.quiesceTimer.Stop()
		d.quiesceTimer = nil
	}
	d.quiesceMu.Unlock()
	// The auto-resume timer can fire at any time, including during shutdown.
	// Relaunching does wg.Add, which panics if it races the shutdown's wg.Wait, so
	// once stopping is set we never relaunch — the sidecars are going down anyway.
	// Stop() also stops the timer, so this guards only the fired-mid-shutdown race.
	if d.stopping.Load() {
		return
	}
	d.ResumeBundledSidecars(rec)
}

// cancelQuiesceTimer stops any armed auto-resume timer without relaunching. Called
// from daemon shutdown so a pending timer can't fire a relaunch after wg.Wait.
func (d *Daemon) cancelQuiesceTimer() {
	d.quiesceMu.Lock()
	if d.quiesceTimer != nil {
		d.quiesceTimer.Stop()
		d.quiesceTimer = nil
	}
	d.quiesceMu.Unlock()
}

// ResumeBundledSidecars relaunches exactly the sidecars a prior quiesce recorded
// and no others, restoring what an upgrade interrupted. It reuses the guarded
// startup entry points, so a host that was disabled in the meantime (or whose
// binary is absent) still will not spawn — the record only says "was running",
// the start function makes the final call.
// Sidecars run under the long-lived runtimeCtx, never a short-lived request ctx.
func (d *Daemon) ResumeBundledSidecars(rec sidecarQuiesceRecord) {
	if rec.embedder {
		d.startEmbedderSidecar(d.runtimeCtx)
	}
	if rec.chat {
		d.startChatSidecar(d.runtimeCtx)
	}
	if rec.controller {
		d.startControllerSidecar(d.runtimeCtx)
	}
}

// stopEmbedderSidecar cancels the running embedder sidecar (if any) and waits,
// bounded, for it to exit; the tracking fields are cleared so a later relaunch
// installs fresh ones. Returns true when a sidecar was actually running.
func (d *Daemon) stopEmbedderSidecar(ctx context.Context) bool {
	d.embedderSidecarMu.Lock()
	stop, done := d.embedderSidecarStop, d.embedderSidecarDone
	d.embedderSidecarStop, d.embedderSidecarDone = nil, nil
	d.embedderSidecarMu.Unlock()
	return stopAndWaitSidecar(ctx, stop, done)
}

// stopChatSidecar is the embedder's twin for the chat sidecar. It is a plain STOP
// (no config reload / relaunch) so quiesce can take the host down without the
// activation semantics of RestartChatSidecar. Whole restarts stay serialized via
// chatSidecarRestartMu at the resume site.
func (d *Daemon) stopChatSidecar(ctx context.Context) bool {
	d.chatSidecarMu.Lock()
	stop, done := d.chatSidecarStop, d.chatSidecarDone
	d.chatSidecarStop, d.chatSidecarDone = nil, nil
	d.chatSidecarMu.Unlock()
	return stopAndWaitSidecar(ctx, stop, done)
}

// stopControllerSidecar cancels the running controller sidecar (if any) and
// waits, bounded, for it to exit.
func (d *Daemon) stopControllerSidecar(ctx context.Context) bool {
	d.controllerSidecarMu.Lock()
	stop, done := d.controllerSidecarStop, d.controllerSidecarDone
	d.controllerSidecarStop, d.controllerSidecarDone = nil, nil
	d.controllerSidecarMu.Unlock()
	return stopAndWaitSidecar(ctx, stop, done)
}

// stopAndWaitSidecar cancels a tracked sidecar and waits for it to exit, bounded
// by ctx and sidecarQuiesceExitTimeout so a stuck child never hangs the caller.
// Returns false (nothing to do) when the sidecar was not running.
func stopAndWaitSidecar(ctx context.Context, stop context.CancelFunc, done chan struct{}) bool {
	if stop == nil {
		return false
	}
	stop()
	if done != nil {
		timer := time.NewTimer(sidecarQuiesceExitTimeout)
		defer timer.Stop()
		select {
		case <-done:
		case <-ctx.Done():
		case <-timer.C:
		}
	}
	return true
}
