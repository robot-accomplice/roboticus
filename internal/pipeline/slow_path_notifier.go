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
	"math/rand"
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

// slowPathPhrases is the steady-state "still working" pool. A slow turn that hits
// the liveness threshold picks one at random, so a session with several slow turns
// does not repeat one canned line every time (operator directive: vary it or drop
// it). No em-dashes (operator hard rule); none may contain the raise-limit
// affordance (that is appended only near the deadline).
var slowPathPhrases = []string{
	"Still on this. It's taking a little longer than usual, so hang tight.",
	"Working through this now. Thanks for your patience.",
	"Give me a moment, I'm still putting this together.",
	"Hang tight, still working on your request.",
	"This one is taking a bit longer than usual. Still on it.",
	"Still thinking this through. Back to you shortly.",
	"Bear with me, this needs a little more time.",
	"Haven't forgotten you. Still working on it.",
	"A little slower than usual on this one. Still going.",
	"Processing this now. Won't be much longer.",
	"Still crunching on this. Thanks for waiting.",
	"One moment, still working through the details.",
	"This is a slower one. Still on it, hang tight.",
	"Working on it. I appreciate your patience.",
	"Still at it. This request needs a bit more time.",
	"Almost there. Still finishing this up.",
	"Give me a beat, still working this out.",
	"Still going on this one. I won't leave you hanging.",
}

// slowPathColdPhrases is the cold-start pool: the bundled local model is still
// loading into memory after a (re)start/upgrade, so the first turn is legitimately
// slow. Every phrase says the model is WARMING UP so the user knows it is loading,
// not stalled. No em-dashes.
var slowPathColdPhrases = []string{
	"Still on this. The local model is warming up (loading into memory after a restart), so the first response is slow. Hang tight.",
	"Working on it. The local model is warming up after a restart, so this first reply takes longer than usual. Bear with me.",
	"Give me a moment. The local model is warming up (first load into memory after a restart), so the opening response is slow. Thanks for waiting.",
	"Still going. The local model is warming up in memory after a restart, so the first turn runs slow. Won't be long.",
	"Hang tight. The local model is warming up after a restart, so the first response takes a bit. I'm on it.",
}

// slowPathDeadlineSuffix is appended when the per-turn deadline is near: inform plus
// an explicit offer to keep going, never a silent wait that ends in a give-up.
const slowPathDeadlineSuffix = " This turn is approaching its time limit. Want me to keep going and raise the limit, or stop here?"

// slowPathInformMessage builds the user-facing notice by selecting phraseIdx from
// the cold-start or steady-state pool (mod the pool size) and, near the deadline,
// appending the raise-limit affordance. Pure function of its inputs so the test can
// pin every branch across the whole pool; the caller supplies a random phraseIdx.
func slowPathInformMessage(coldStart, deadlineNear bool, phraseIdx int) string {
	pool := slowPathPhrases
	if coldStart {
		pool = slowPathColdPhrases
	}
	if phraseIdx < 0 {
		phraseIdx = -phraseIdx
	}
	msg := pool[phraseIdx%len(pool)]
	if deadlineNear {
		msg += slowPathDeadlineSuffix
	}
	return msg
}

// markSlowPathInformed records that the slow-path interstitial has fired for sessionID and
// reports whether this is the FIRST time (true => deliver now). Session-scoped so the "still
// working" notice shows once per CONVERSATION, not once per turn — consecutive slow turns no
// longer repeat it (#27). An empty sessionID returns true (the caller's per-turn guard still
// prevents intra-turn spam). The set is bounded: on overflow it resets rather than growing
// unbounded, so the worst case is one extra interstitial for an already-informed session.
func (p *Pipeline) markSlowPathInformed(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	p.slowPathSessionsMu.Lock()
	defer p.slowPathSessionsMu.Unlock()
	if _, ok := p.slowPathSessions[sessionID]; ok {
		return false
	}
	if p.slowPathSessions == nil || len(p.slowPathSessions) >= slowPathSessionsCap {
		p.slowPathSessions = make(map[string]struct{}, 64)
	}
	p.slowPathSessions[sessionID] = struct{}{}
	return true
}

// slowPathInform fires the user-facing slow-path notice once per CONVERSATION. Called from
// the watchdog when a stage crosses the liveness threshold. Two guards compose: the per-turn
// flag in pipelineContext stops repeated watchdog probes within one turn from spamming, and
// the session-scoped set (markSlowPathInformed) stops consecutive slow turns from repeating
// the notice across the conversation. A nil notifier is a no-op.
func (p *Pipeline) slowPathInform(ctx context.Context, pc *pipelineContext) {
	if p.slowPathNotifier == nil || pc == nil {
		return
	}
	if pc.slowPathInformed {
		return
	}
	pc.slowPathInformed = true

	sessionID := ""
	if pc.session != nil {
		sessionID = pc.session.ID
	}
	if !p.markSlowPathInformed(sessionID) {
		return
	}

	deadlineNear := false
	if dl, ok := ctx.Deadline(); ok {
		deadlineNear = time.Until(dl) <= slowPathDeadlineWindow
	}
	p.slowPathNotifier.Deliver(ctx, SlowPathInform{
		Platform: pc.input.Platform,
		ChatID:   pc.input.ChatID,
		SenderID: pc.input.SenderID,
		AgentID:  pc.input.AgentID,
		Message:  slowPathInformMessage(llm.BundledChatSidecarLoading(), deadlineNear, rand.Intn(1<<20)),
	})
}
