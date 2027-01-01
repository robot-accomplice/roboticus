// Package slowpath owns the user-facing slow-path inform seam: the proactive
// counterpart to the operator-only stage liveness watchdog and the post-hoc failure presenter.
//
// Standing requirement (feedback_failure_ux_inform_not_giveup): a slow but
// not-yet-failed turn must NOT be silent to the user until it either completes
// or times out. When a stage crosses the liveness threshold the user gets a
// proactive "still working" notice; as the per-turn deadline approaches, the
// notice also offers to raise the limit — never a silent wait that ends in a
// canned give-up.
package slowpath

import (
	"context"
	"fmt"
	"math/rand"
	"strings"
	"sync"
	"time"

	"roboticus/internal/llm"
)

// LivenessState classifies what a long-running turn is actually doing.
type LivenessState string

const (
	LivenessLive    LivenessState = "live"
	LivenessQueued  LivenessState = "queued"
	LivenessStalled LivenessState = "stalled"
)

// LivenessSignal carries real runtime progress signal so the slow-path notice
// narrates observed activity rather than a blind "still working" message.
type LivenessSignal struct {
	State      LivenessState
	Activity   string
	QueueAhead int
	Provider   string
}

// Inform carries one proactive in-flight notice destined for the user's
// channel. The pipeline produces it; a notifier wired by the daemon delivers it
// to the right channel/chat. Routing identity (Platform/ChatID/SenderID/AgentID)
// is copied from the turn Input so the delivery seam needs nothing else.
type Inform struct {
	Platform string
	ChatID   string
	SenderID string
	AgentID  string
	// Message is the user-facing text. Cold-start aware and, when the deadline
	// is near, carries the "want me to keep going / raise the limit?" affordance.
	Message string
	// Signal carries real observed liveness state (live / queued / stalled)
	// and current activity when available.
	Signal *LivenessSignal
}

// Notifier delivers a proactive in-flight "still working" notice to the
// user's channel mid-turn. The pipeline cannot import the channel router
// directly (layering), so the daemon wires a concrete notifier and the pipeline
// fires it from the watchdog. A nil notifier is a safe no-op: tests and
// non-channel turns simply deliver nothing.
//
// Deliver MUST be non-blocking from the pipeline's perspective (the watchdog
// goroutine calls it) — the daemon-side implementation should hand off to the
// channel router without waiting on network I/O.
type Notifier interface {
	Deliver(ctx context.Context, inform Inform)
}

// DeadlineWindow is how close to the per-turn deadline the inform
// switches from a plain "still working" notice to one that also offers to raise
// the limit. Within this window the user is told the turn may run out of time
// and asked whether to keep going — instead of a silent wait that ends in a
// give-up. No deadline on the context => no "raise the limit?" affordance.
const DeadlineWindow = 15 * time.Second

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

// sessionsCap bounds the slow-path dedup set. On overflow the set resets, so the
// worst case is one extra interstitial for an already-informed session — never a leak.
const sessionsCap = 4096

// Informer delivers the slow-path notice once per CONVERSATION. It owns the notifier and the
// session-scoped dedup set, which the pipeline held as three separate fields before KOP-441
// slice 13. A nil *Informer, or one built with a nil notifier, is a safe no-op.
type Informer struct {
	notifier Notifier
	// sessionsMu guards sessions: the IDs that have already seen the interstitial, so it fires
	// once per CONVERSATION, not once per turn (consecutive slow turns previously repeated it).
	// Bounded (sessionsCap) so a long-lived daemon cannot leak.
	sessionsMu sync.Mutex
	sessions   map[string]struct{}
}

// NewInformer returns an Informer that delivers through n. A nil n gives an Informer that
// never delivers.
func NewInformer(n Notifier) *Informer {
	return &Informer{notifier: n}
}

// Enabled reports whether a notifier is wired. The pipeline checks it before it consumes its
// per-turn guard, so a later-wired notifier would still fire.
func (i *Informer) Enabled() bool {
	return i != nil && i.notifier != nil
}

// MarkInformed records that the slow-path interstitial has fired for sessionID and
// reports whether this is the FIRST time (true => deliver now). Session-scoped so the "still
// working" notice shows once per CONVERSATION, not once per turn — consecutive slow turns no
// longer repeat it (#27). An empty sessionID returns true (the caller's per-turn guard still
// prevents intra-turn spam). The set is bounded: on overflow it resets rather than growing
// unbounded, so the worst case is one extra interstitial for an already-informed session.
func (i *Informer) MarkInformed(sessionID string) bool {
	if sessionID == "" {
		return true
	}
	i.sessionsMu.Lock()
	defer i.sessionsMu.Unlock()
	if _, ok := i.sessions[sessionID]; ok {
		return false
	}
	if i.sessions == nil || len(i.sessions) >= sessionsCap {
		i.sessions = make(map[string]struct{}, 64)
	}
	i.sessions[sessionID] = struct{}{}
	return true
}

// Notify delivers the notice for sessionID unless that session has already seen it. route
// carries the channel routing identity; Notify fills in the Message. Near the context
// deadline the message also offers to raise the limit. A disabled Informer is a no-op.
func (i *Informer) Notify(ctx context.Context, sessionID string, route Inform) {
	if !i.Enabled() || !i.MarkInformed(sessionID) {
		return
	}
	deadlineNear := false
	if dl, ok := ctx.Deadline(); ok {
		deadlineNear = time.Until(dl) <= DeadlineWindow
	}
	if route.Signal != nil && route.Signal.State != "" {
		route.Message = slowPathSignalMessage(*route.Signal, llm.BundledChatSidecarLoading(), deadlineNear)
	} else {
		route.Message = slowPathInformMessage(llm.BundledChatSidecarLoading(), deadlineNear, rand.Intn(1<<20))
	}
	i.notifier.Deliver(ctx, route)
}

func slowPathSignalMessage(sig LivenessSignal, coldStart, deadlineNear bool) string {
	activity := strings.TrimSpace(sig.Activity)
	var msg string
	switch sig.State {
	case LivenessQueued:
		if sig.QueueAhead > 0 {
			msg = fmt.Sprintf("Waiting in the local model queue (%d ahead).", sig.QueueAhead)
		} else {
			msg = "Waiting in the local model queue."
		}
	case LivenessStalled:
		if activity != "" {
			msg = fmt.Sprintf("This turn appears stalled (%s).", activity)
		} else {
			msg = "This turn appears stalled and is not making progress."
		}
	default:
		if coldStart {
			msg = "The local model is warming up in memory after a restart. Hang tight."
		} else if activity != "" {
			msg = fmt.Sprintf("Still working (%s).", activity)
		} else {
			msg = "Still generating your response."
		}
	}
	if deadlineNear {
		msg += slowPathDeadlineSuffix
	}
	return msg
}
