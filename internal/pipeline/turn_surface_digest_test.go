package pipeline

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"roboticus/internal/llm"
)

type surfaceEvent struct {
	eventType string
	status    string
	details   map[string]any
}

type surfaceObserver struct{ events []surfaceEvent }

func (o *surfaceObserver) RecordEvent(eventType, status, _, _ string, details map[string]any) string {
	o.events = append(o.events, surfaceEvent{eventType: eventType, status: status, details: details})
	return ""
}

func (o *surfaceObserver) RecordTimedEvent(eventType, status, operatorSummary, userSummary string, _ time.Time, _ string, details map[string]any) string {
	return o.RecordEvent(eventType, status, operatorSummary, userSummary, details)
}
func (o *surfaceObserver) SetSummaryField(string, any)         {}
func (o *surfaceObserver) IncrementSummaryCounter(string, int) {}

func (o *surfaceObserver) last(t *testing.T) surfaceEvent {
	t.Helper()
	for i := len(o.events) - 1; i >= 0; i-- {
		if o.events[i].eventType == "tool_surface_installed" {
			return o.events[i]
		}
	}
	t.Fatal("no tool_surface_installed event was recorded")
	return surfaceEvent{}
}

func toolDef(name, description, params string) llm.ToolDef {
	return llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{
		Name: name, Description: description, Parameters: json.RawMessage(params),
	}}
}

// The digest must cover every part of a def that reaches the system block, and the
// ORDER of the defs. A digest over names alone would report "unchanged" after a
// reworded description or a re-sorted set, while llama.cpp had already dropped the
// KV cache and the turn had paid the re-prefill the freeze exists to avoid.
func TestToolSurfaceDigest_CoversTheRenderedBytes(t *testing.T) {
	base := []llm.ToolDef{
		toolDef("search_files", "find files", `{"type":"object"}`),
		toolDef("write_file", "write a file", `{"type":"object"}`),
	}
	digest := toolSurfaceDigest(base)

	if digest == "" {
		t.Fatal("a non-empty surface must produce a digest")
	}
	if toolSurfaceDigest(base) != digest {
		t.Fatal("the digest must be stable for an unchanged surface, or every turn reports a break")
	}
	reordered := []llm.ToolDef{base[1], base[0]}
	if toolSurfaceDigest(reordered) == digest {
		t.Fatal("the same tools in a different order are different bytes; the digest must change")
	}
	reworded := []llm.ToolDef{toolDef("search_files", "locate files", `{"type":"object"}`), base[1]}
	if toolSurfaceDigest(reworded) == digest {
		t.Fatal("a changed description is rendered into the system block; the digest must change")
	}
	reshaped := []llm.ToolDef{base[0], toolDef("write_file", "write a file", `{"type":"object","required":["path"]}`)}
	if toolSurfaceDigest(reshaped) == digest {
		t.Fatal("a changed parameter schema is rendered into the system block; the digest must change")
	}
	if toolSurfaceDigest(nil) != "" {
		t.Fatal("an empty surface has no digest to compare")
	}
}

// The turn-to-turn comparison is the whole point of the record. A frozen surface that
// moves between turns is the defect the freeze was added to prevent, so it must be a
// warning; the first turn of a session has nothing to differ from.
func TestRecordToolSurfaceInstalled_FlagsAFrozenSurfaceThatMoved(t *testing.T) {
	sess := NewSession("sess-surface", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"search_files"})
	sess.SetSelectedToolDefs([]llm.ToolDef{toolDef("search_files", "find files", `{"type":"object"}`)})
	obs := &surfaceObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	recordToolSurfaceInstalled(ctx, sess, "tool_pruning")
	first := obs.last(t)
	if first.details["changed_from_previous_turn"] != false || first.status != "info" {
		t.Fatalf("the first surface of a session is not a change; got %#v", first)
	}

	// Same surface, next turn: the freeze held.
	recordToolSurfaceInstalled(ctx, sess, "tool_pruning")
	held := obs.last(t)
	if held.details["changed_from_previous_turn"] != false || held.status != "info" {
		t.Fatalf("an unchanged frozen surface must not be reported as a break; got %#v", held)
	}

	// A tool appears on the next turn: the frozen prefix moved.
	sess.SetSelectedToolDefs(append(sess.SelectedToolDefs(),
		toolDef("write_file", "write a file", `{"type":"object"}`)))
	recordToolSurfaceInstalled(ctx, sess, "tool_pruning")
	moved := obs.last(t)
	if moved.details["changed_from_previous_turn"] != true {
		t.Fatalf("a changed frozen surface must be reported as a change; got %#v", moved.details)
	}
	if moved.status != "warn" {
		t.Fatalf("status = %q, want warn: a frozen surface that moves costs a full re-prefill", moved.status)
	}
	if moved.details["tools"] != 2 || moved.details["frozen"] != true || moved.details["stage"] != "tool_pruning" {
		t.Fatalf("the event must carry the surface size, the frozen flag and the stage; got %#v", moved.details)
	}
	if moved.details["previous_digest"] == moved.details["surface_digest"] {
		t.Fatal("the event must carry both digests so a reader can see which surface replaced which")
	}
}

// The control. A ranked turn re-ranks per query by design, so a change there is
// expected and must not be recorded as a warning, or the warning count becomes noise.
func TestRecordToolSurfaceInstalled_ARankedChangeIsNotAWarning(t *testing.T) {
	sess := NewSession("sess-ranked", "agent-1", "TestBot")
	sess.SetSelectedToolDefs([]llm.ToolDef{toolDef("search_files", "find files", `{"type":"object"}`)})
	obs := &surfaceObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	recordToolSurfaceInstalled(ctx, sess, "tool_pruning")
	sess.SetSelectedToolDefs([]llm.ToolDef{toolDef("send_mail", "send mail", `{"type":"object"}`)})
	recordToolSurfaceInstalled(ctx, sess, "tool_pruning")

	ev := obs.last(t)
	if ev.details["changed_from_previous_turn"] != true || ev.details["frozen"] != false {
		t.Fatalf("a ranked turn that re-ranked must be recorded as a change, unfrozen; got %#v", ev.details)
	}
	if ev.status != "info" {
		t.Fatalf("status = %q, want info: re-ranking per query is the ranked path's design", ev.status)
	}
}
