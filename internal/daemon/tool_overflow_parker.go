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
	if n, err := mm.CountScratchpadWithTag(ctx, sessionID, taskID, digest); err == nil && n > 0 {
		log.Debug().Str("tool", toolName).Str("digest", digest).
			Msg("oversized tool output already parked for this task; returning the existing reference")
		return agent.ToolOverflowTag, nil
	}

	// Then bound. Content addressing handles the repeated-payload case; this handles the other one,
	// a long-lived session parking many DIFFERENT oversized results. Refusing is honest: the caller
	// renders a notice saying the remainder could not be stored, which tells the agent to narrow its
	// request rather than believe in a retrieval path that is silently full.
	if n, err := mm.CountScratchpadEntries(ctx, sessionID, taskID); err == nil && n >= core.MaxParkedOverflowPerTask {
		return "", fmt.Errorf("park tool overflow: task already holds %d scratchpad entries (cap %d); narrow the request instead",
			n, core.MaxParkedOverflowPerTask)
	}

	// REDACT before it lands. This is a durable, model-readable row retained for the archive window,
	// so it is exactly the kind of write tool_calls already scrubs (loop_progress.go redacts tool
	// INPUT before its equivalent persistence). Only the browser tools scrub their own output today;
	// http_fetch, file, mail and MCP-bridge output do not, so anything past the context budget --
	// bearer tokens, session cookies, raw page content -- would otherwise be parked verbatim.
	// Redacting here covers every tool at the single choke point rather than per-tool, which is the
	// mistake that produced the read_page-only context cap this same range had to generalize.
	safe, found := agenttools.RedactSecrets(content)
	if len(found) > 0 {
		// Fail LOUD about the redaction itself: an operator needs to know a tool emitted credential
		// shapes, and a silent scrub hides that the upstream tool is leaking them in the first place.
		log.Warn().Str("tool", toolName).Strs("kinds", found).
			Msg("redacted credential shapes from oversized tool output before parking it")
	}
	if _, err := mm.WriteScratchpad(ctx, sessionID, taskID,
		fmt.Sprintf("Remainder of %s output:\n%s", toolName, safe),
		[]string{agent.ToolOverflowTag, toolName, digest}); err != nil {
		return "", fmt.Errorf("park tool overflow: write: %w", err)
	}
	return agent.ToolOverflowTag, nil
}
