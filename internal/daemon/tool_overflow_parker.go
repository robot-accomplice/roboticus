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
	"fmt"

	"roboticus/internal/agent"
	"roboticus/internal/agent/memory"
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
	if _, err := mm.WriteScratchpad(ctx, sessionID, taskID,
		fmt.Sprintf("Remainder of %s output:\n%s", toolName, content),
		[]string{agent.ToolOverflowTag, toolName}); err != nil {
		return "", fmt.Errorf("park tool overflow: write: %w", err)
	}
	return agent.ToolOverflowTag, nil
}
