// tool_overflow_parker.go stores the part of an oversized tool result that will not fit the
// per-result context budget, so it is retrievable rather than lost.
//
// The task scratchpad is the right home and not a convenient one: a parked overflow is exactly what
// a scratchpad is for -- task-scoped working state the turn should carry a POINTER to rather than
// the payload, with a defined death when the task ends. It also makes the retrieval path REAL: the
// agent already has a scratchpad tool that reads by tag, so the reference the notice hands back is
// something it can act on today, not a promise.
package daemon

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

type scratchpadOverflowParker struct {
	store *db.Store
}

// newScratchpadOverflowParker returns the parker, or nil when there is no store to park into. A nil
// parker still bounds oversized results; the agent is simply told the remainder is unavailable
// instead of being pointed at a retrieval path that does not exist.
func newScratchpadOverflowParker(store *db.Store) agent.OverflowParker {
	if store == nil {
		return nil
	}
	return &scratchpadOverflowParker{store: store}
}

// ParkToolOverflow files the withheld content on the session's current task pad and returns the tag
// to read it back by.
func (p *scratchpadOverflowParker) ParkToolOverflow(ctx context.Context, sessionID, toolName, content string) (string, error) {
	mm := memory.NewManager(memory.Config{}, p.store)
	taskID, err := mm.CurrentScratchpadTaskID(ctx, sessionID)
	if err != nil {
		return "", fmt.Errorf("park tool overflow: resolve task: %w", err)
	}
	// Tagged with BOTH the generic overflow tag and the tool name, so the agent can ask for "the
	// rest of that fetch" specifically rather than pulling every parked overflow in the task.
	// CONTENT-ADDRESS first. The measured behaviour this exists to stop is the SAME oversized result
	// returned over and over -- 256 KiB byte-identical ten times, and 77% of all large tool output
	// across those sessions was content the session already had. Writing a fresh row per call would
	// relocate that duplication into SQLite instead of removing it, and reading the tag back would
	// concatenate every copy into one oversized result, which the budget then bounds and re-parks:
	// a loop that grows on every traversal. A digest makes a repeat a no-op that returns the
	// EXISTING reference, which also breaks that loop -- re-parking already-parked content becomes
	// a lookup rather than a write.
	digest := fmt.Sprintf("sha:%x", sha256.Sum256([]byte(content)))[:20]

	// Dedup check, cap check and write run as ONE transaction (KOP-118 (#352)). They used to be three
	// independent statements, so two concurrent parks for the same session and task could both pass
	// the first two before either wrote. The pipeline's per-session serialization lock covers the
	// common path, but it returns an empty key -- no lock -- for session-resolution modes other than
	// SessionFromChannel and SessionFromBody, so that mitigation is configuration-dependent.
	//
	// Redaction happens inside ParkScratchpad, at the same sink WriteScratchpad scrubs at, so the
	// parked remainder cannot carry a credential no matter which caller files it.
	// RedactSecrets, not the sink's Credentials-only scrub, and BOTH run. Parked overflow is
	// untrusted-REMOTE content (http_fetch, page text, mail bodies), so operator IDENTITY echoed
	// back by a page must not come to rest here either -- that is the directional distinction in
	// internal/redact, and the sink cannot make it because it does not know where its content came
	// from. The second pass inside ParkScratchpad is idempotent.
	safe, found := agenttools.RedactSecrets(content)
	if len(found) > 0 {
		// Fail LOUD about the redaction itself: an operator needs to know a tool emitted credential
		// shapes, and a silent scrub hides that the upstream tool is leaking them in the first place.
		log.Warn().Str("tool", toolName).Strs("kinds", found).
			Msg("redacted credential shapes from oversized tool output before parking it")
	}
	alreadyParked, err := mm.ParkScratchpad(ctx, sessionID, taskID,
		fmt.Sprintf("Remainder of %s output:\n%s", toolName, safe),
		[]string{agent.ToolOverflowTag, toolName, digest},
		digest, core.MaxParkedOverflowPerTask)
	if alreadyParked {
		log.Debug().Str("tool", toolName).Str("digest", digest).
			Msg("oversized tool output already parked for this task; returning the existing reference")
		return agent.ToolOverflowTag, nil
	}
	if errors.Is(err, memory.ErrScratchpadTaskFull) {
		// Refusing is honest: the caller renders a notice saying the remainder could not be stored,
		// which tells the agent to narrow its request rather than believe in a retrieval path that
		// is silently full.
		return "", fmt.Errorf("park tool overflow: %w; narrow the request instead", err)
	}
	if err != nil {
		return "", fmt.Errorf("park tool overflow: write: %w", err)
	}
	return agent.ToolOverflowTag, nil
}
