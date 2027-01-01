package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"roboticus/internal/agent/memory"
	"roboticus/internal/db"
)

// ScratchpadTool gives the agent an externalized working surface for multi-stage work (GH KOP-22 (#253)).
//
// The point is context economy in service of answer fidelity. A multi-stage run accumulates a plan,
// intermediate findings, partial state, and link maps; carrying all of it forward bloats every
// later turn, and a bloated context degrades cognition. The pad holds the payload durably so the
// turn can carry a POINTER and the agent re-reads only what it needs, when it needs it.
//
// It is task-scoped and mortal by design: a pad expires with its task, is archived as a forensic
// record, and is eventually distilled. It is NOT the place for durable facts (recall_memory) or
// durable structure (the agent vault); using it as one is how a memory system becomes a landfill.
type ScratchpadTool struct {
	store *db.Store
}

// NewScratchpadTool creates the scratchpad tool. A nil store leaves it gracefully unavailable.
func NewScratchpadTool(store *db.Store) *ScratchpadTool {
	return &ScratchpadTool{store: store}
}

func (t *ScratchpadTool) Name() string { return "scratchpad" }

func (t *ScratchpadTool) Description() string {
	return "Your working surface for multi-stage work. Use action 'write' to park a finding, a plan " +
		"step, partial state, or a link map you will need later, so you do not have to carry it in " +
		"context; use 'read' to get it back. Tag entries when you write them and filter by those tags " +
		"when you read, so you can pull back just the part you need. This is scratch state for the " +
		"task you are working on right now, and it is discarded when that task ends: durable facts " +
		"belong in memory, not here."
}

func (t *ScratchpadTool) Risk() RiskLevel { return RiskSafe }

func (t *ScratchpadTool) ParameterSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"action": {
				"type": "string",
				"enum": ["write", "read"],
				"description": "'write' to park something for later, 'read' to get it back."
			},
			"content": {
				"type": "string",
				"description": "What to park. Required for 'write'."
			},
			"tags": {
				"type": "array",
				"items": {"type": "string"},
				"description": "Marks for this entry (e.g. ['linkmap','example-target.test']). On 'read' these filter to entries carrying ALL of them; omit to get the whole surface."
			}
		},
		"required": ["action"]
	}`)
}

func (t *ScratchpadTool) Execute(ctx context.Context, argsJSON string, tctx *Context) (*Result, error) {
	if t.store == nil {
		return &Result{Output: "scratchpad not available: no memory store is configured"}, nil
	}
	if tctx == nil || strings.TrimSpace(tctx.SessionID) == "" {
		return &Result{Output: "scratchpad not available: this turn has no session to scope a pad to"}, nil
	}
	var args struct {
		Action  string   `json:"action"`
		Content string   `json:"content"`
		Tags    []string `json:"tags"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return &Result{Output: "invalid arguments: " + err.Error()}, nil
	}

	mm := memory.NewManager(memory.Config{}, t.store)
	taskID, err := mm.CurrentScratchpadTaskID(ctx, tctx.SessionID)
	if err != nil {
		return &Result{Output: "scratchpad: could not resolve the current task: " + err.Error()}, nil
	}

	switch strings.ToLower(strings.TrimSpace(args.Action)) {
	case "write":
		if strings.TrimSpace(args.Content) == "" {
			return &Result{Output: "scratchpad write needs content"}, nil
		}
		tags := args.Tags
		if tctx.UntrustedSource != "" {
			// The turn read outside-author text, so this entry may copy it. Distillation holds what
			// it finds in a tagged entry for the operator (KOP-311).
			tags = append(append([]string(nil), tags...), memory.UntrustedTag(tctx.UntrustedSource))
		}
		if _, err := mm.WriteScratchpad(ctx, tctx.SessionID, taskID, args.Content, tags); err != nil {
			return &Result{Output: "scratchpad write failed: " + err.Error()}, nil
		}
		return &Result{Output: fmt.Sprintf("Parked on the scratchpad%s. Read it back with action 'read'.",
			renderTagSuffix(args.Tags))}, nil

	case "read":
		pads, err := mm.ReadScratchpad(ctx, tctx.SessionID, taskID, args.Tags)
		if err != nil {
			return &Result{Output: "scratchpad read failed: " + err.Error()}, nil
		}
		if len(pads) == 0 {
			// Say plainly that the surface is empty. A vague answer here invites the model to
			// report a lookup failure to the user, which is not what an empty pad means.
			return &Result{Output: fmt.Sprintf("The scratchpad has no entries%s yet.", renderTagSuffix(args.Tags))}, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "Scratchpad (%d entr%s%s):\n", len(pads), plural(len(pads)), renderTagSuffix(args.Tags))
		for i, p := range pads {
			fmt.Fprintf(&b, "%d. %s%s\n", i+1, p.Content, renderTagSuffix(p.Tags))
		}
		return &Result{Output: strings.TrimRight(b.String(), "\n"), OutsideAuthor: padsCarryOutsideText(pads)}, nil

	default:
		return &Result{Output: "scratchpad: action must be 'write' or 'read'"}, nil
	}
}

func renderTagSuffix(tags []string) string {
	var cleaned []string
	for _, t := range tags {
		if t = strings.TrimSpace(t); t != "" {
			cleaned = append(cleaned, t)
		}
	}
	if len(cleaned) == 0 {
		return ""
	}
	return " [" + strings.Join(cleaned, ", ") + "]"
}

func plural(n int) string {
	if n == 1 {
		return "y"
	}
	return "ies"
}
