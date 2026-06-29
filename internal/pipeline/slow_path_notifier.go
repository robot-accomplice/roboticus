// Code organization: part of package pipeline. Defines the user-facing
// slow-path inform seam — the proactive counterpart to the operator-only
// stage liveness watchdog and the post-hoc failure presenter.
//
// Standing requirement (feedback_failure_ux_inform_not_giveup): a slow but
// not-yet-failed turn must NOT be silent to the user until it either completes
// or times out. When a stage crosses the liveness threshold the user gets a
// proactive "still working" notice; as the per-turn deadline approaches, the
// notice also offers to raise the limit — never a silent wait that ends in a
// canned give-up.
package pipeline

import (
	"context"
	"time"

	"roboticus/internal/llm"
)

// SlowPathInform carries one proactive in-flight notice destined for the user's
// channel. The pipeline produces it; a notifier wired by the daemon delivers it
// to the right channel/chat. Routing identity (Platform/ChatID/SenderID/AgentID)
// is copied from the turn Input so the delivery seam needs nothing else.
type SlowPathInform struct {
	Platform string
	ChatID   string
	SenderID string
	AgentID  string
	// Message is the user-facing text. Cold-start aware and, when the deadline
	// is near, carries the "want me to keep going / raise the limit?" affordance.
	Message string
}

// SlowPathNotifier delivers a proactive in-flight "still working" notice to the
// user's channel mid-turn. The pipeline cannot import the channel router
// directly (layering), so the daemon wires a concrete notifier and the pipeline
// fires it from the watchdog. A nil notifier is a safe no-op: tests and
// non-channel turns simply deliver nothing.
//
// Deliver MUST be non-blocking from the pipeline's perspective (the watchdog
// goroutine calls it) — the daemon-side implementation should hand off to the
// channel router without waiting on network I/O.
type SlowPathNotifier interface {
	Deliver(ctx context.Context, inform SlowPathInform)
}

// slowPathDeadlineWindow is how close to the per-turn deadline the inform
// switches from a plain "still working" notice to one that also offers to raise
// the limit. Within this window the user is told the turn may run out of time
// and asked whether to keep going — instead of a silent wait that ends in a
// give-up. No deadline on the context => no "raise the limit?" affordance.
const slowPathDeadlineWindow = 15 * time.Second

// slowPathInformMessage builds the user-facing notice. It is cold-start aware
// (the bundled local model warming up reads very differently from a steady-state
// slow turn) and deadline aware (near the limit it offers to keep going). Pure
// function of its inputs so the test can pin every branch.
func slowPathInformMessage(coldStart, deadlineNear bool) string {
	var msg string
	if coldStart {
		// The bundled local model is still loading into memory after a
		// (re)start/upgrade; the first turn is legitimately slow until it
		// finishes. Say so rather than leave the user staring at silence.
		msg = "Still working on this — the local model is warming up (loading into memory after a restart), so the first response is slow. Hang tight."
	} else {
		msg = "Still working on this — it's taking a little longer than usual. Hang tight."
	}
	if deadlineNear {
		msg += " This turn is approaching its time limit; want me to keep going and raise the limit, or stop here?"
	}
	return msg
}

// slowPathInform fires the user-facing slow-path notice exactly once per turn.
// Called from the watchdog when a stage crosses the liveness threshold. The
// once-per-turn guard lives in pipelineContext (fired) so a long stage producing
// repeated watchdog probes never spams the user. A nil notifier is a no-op.
func (p *Pipeline) slowPathInform(ctx context.Context, pc *pipelineContext) {
	if p.slowPathNotifier == nil || pc == nil {
		return
	}
	if pc.slowPathInformed {
		return
	}
	pc.slowPathInformed = true

	deadlineNear := false
	if dl, ok := ctx.Deadline(); ok {
		deadlineNear = time.Until(dl) <= slowPathDeadlineWindow
	}
	p.slowPathNotifier.Deliver(ctx, SlowPathInform{
		Platform: pc.input.Platform,
		ChatID:   pc.input.ChatID,
		SenderID: pc.input.SenderID,
		AgentID:  pc.input.AgentID,
		Message:  slowPathInformMessage(llm.BundledChatSidecarLoading(), deadlineNear),
	})
}
