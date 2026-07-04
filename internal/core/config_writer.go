package core

import "context"

// Config-write serialization.
//
// Every config-file read-modify-write in the process funnels through a single
// writer goroutine so two writers can never interleave their load -> mutate ->
// write and lose an update (writer B reads before writer A writes, then B's full
// rewrite silently discards A's change). v1.4.0 is the first release with several
// concurrent config writers — the dashboard OAuth background persist, the agent
// set_config tool, the mechanic autonomic ACT primitives, and background model
// installs — which is what turns a latent gap into a real lost-update race.
//
// This is a channel-actor, NOT a mutex, on purpose: callers hold no lock, so a
// config write can never deadlock against another lock the caller holds, and the
// single consumer serializes by construction. The db layer's serialized writer is
// the sibling pattern (see WithDBWriter); this is its config-file analogue.
//
// INVARIANT: a function submitted to RunSerializedConfigWrite must perform its
// ENTIRE load -> mutate -> write cycle and must NOT itself call
// RunSerializedConfigWrite (the single consumer would deadlock on re-entry). The
// config-write entry points do not call one another, which keeps this true.

type configWriteReq struct {
	fn    func() error
	reply chan error
}

// configWriteCh feeds the single config-writer goroutine. Unbuffered: a submit
// blocks until the writer is ready to take it, which the caller's context guards.
var configWriteCh = make(chan configWriteReq)

func init() { go configWriterLoop() }

// configWriterLoop is the sole config writer. It runs each submitted cycle to
// completion before taking the next, so no two config writes overlap. The reply
// channel is buffered(1), so a caller that has stopped waiting (context cancelled)
// never blocks the writer.
func configWriterLoop() {
	for req := range configWriteCh {
		req.reply <- req.fn()
	}
}

// RunSerializedConfigWrite runs fn as the sole config writer, serialized against
// every other config read-modify-write in the process. fn MUST do its whole
// load -> mutate -> write cycle and MUST NOT call RunSerializedConfigWrite (see the
// package invariant). Returns fn's error. If ctx is cancelled before the writer
// accepts the submission, returns ctx.Err() without running fn; once accepted, fn
// runs to completion (config writes are bounded file I/O) and its real result is
// returned so a caller never sees a spurious cancel masking a completed write.
func RunSerializedConfigWrite(ctx context.Context, fn func() error) error {
	reply := make(chan error, 1)
	select {
	case configWriteCh <- configWriteReq{fn: fn, reply: reply}:
	case <-ctx.Done():
		return ctx.Err()
	}
	return <-reply
}
