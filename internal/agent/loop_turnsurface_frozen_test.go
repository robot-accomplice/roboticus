// Code organization: part of package agent, split by responsibility to honor the ~500-line cap.
//
// These tests cover the KOP-419 branch in the mid-turn shaping phases: what a phase does when the
// turn owes an action and the FROZEN persona surface holds no tool that can perform it, and what it
// still does on a ranked surface. The ranked cases are controls: without them a frozen assertion
// passes whenever the phase does nothing at all, for any reason.
package agent

import (
	"context"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
)

// A frozen surface is the operator's choice, rendered byte-identical turn to turn so the KV cache
// survives. A phase must not append to it: the append both breaks the prefix (a full re-prefill,
// about 44s on the test host) and overrides what OS.toml exposed. The absence is reported instead.
func TestDelegationPhase_FrozenSurfaceReportsGapAndDoesNotAppend(t *testing.T) {
	sess := NewSession("sess-frozen-deleg", "agent-1", "TestBot")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationDelegation)})
	sess.SetFrozenToolNames([]string{"get_subagent_status"})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_subagent_status"}},
	}}
	reg := NewToolRegistry()
	reg.Register(&agenttools.OrchestrateSubagentsTool{})

	instruction, constrained, surfaceGap := constrainRequestToolsForDelegationPhase(sess, req, reg)
	if constrained || instruction != "" {
		t.Fatal("a frozen surface without the delegation tool must not be shaped: the directive would name a tool the model cannot see")
	}
	if surfaceGap != string(agenttools.OperationDelegation) {
		t.Fatalf("surfaceGap = %q, want the delegation operation class", surfaceGap)
	}
	if len(req.Tools) != 1 {
		t.Fatalf("the frozen tool prefix must be untouched; got %d tools", len(req.Tools))
	}
}

// The control. On a ranked surface an absent tool means the pruner dropped it, which is the failure
// the clone soak and the KOP-93 memory RCA measured, so the pin still happens.
func TestDelegationPhase_RankedSurfaceStillPinsTheTool(t *testing.T) {
	sess := NewSession("sess-ranked-deleg", "agent-1", "TestBot")
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationDelegation)})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "get_subagent_status"}},
	}}
	reg := NewToolRegistry()
	reg.Register(&agenttools.OrchestrateSubagentsTool{})

	_, constrained, surfaceGap := constrainRequestToolsForDelegationPhase(sess, req, reg)
	if !constrained || surfaceGap != "" {
		t.Fatalf("a ranked surface must still be shaped; constrained=%v gap=%q", constrained, surfaceGap)
	}
	if len(req.Tools) != 2 || req.Tools[1].Function.Name != "orchestrate-subagents" {
		t.Fatalf("orchestrate-subagents must be pinned on a ranked surface; got %#v", req.Tools)
	}
}

// The artifact-write phase narrows rather than appends, so an empty write set leaves it nothing to
// work with. It must report the gap rather than return a directive for an action no tool can take.
func TestArtifactWritePhase_NoWriteToolReportsGap(t *testing.T) {
	sess := NewSession("sess-no-write-tool", "agent-1", "TestBot")
	sess.SetExpectedArtifactPaths([]string{"tmp/report.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
	}}

	instruction, constrained, surfaceGap := constrainRequestToolsForArtifactWritePhase(sess, req)
	if constrained || instruction != "" {
		t.Fatal("a surface with no artifact-write tool must not be shaped")
	}
	if surfaceGap != string(agenttools.OperationArtifactWrite) {
		t.Fatalf("surfaceGap = %q, want the artifact-write operation class", surfaceGap)
	}
	if len(req.Tools) != 1 {
		t.Fatalf("an unshaped request must not have its tools mutated; got %d", len(req.Tools))
	}
}

// Rule 13: a phase that changes the rendered tool set on a frozen turn costs a full re-prefill, and
// an unattributable 44s is exactly what makes an A/B latency readout useless. The change must be in
// the record, marked as a frozen-path break.
func TestApplyTurnSurfacePhase_RecordsThePrefixBreak(t *testing.T) {
	sess := NewSession("sess-frozen-break", "agent-1", "TestBot")
	sess.SetExpectedArtifactPaths([]string{"tmp/report.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	sess.SetFrozenToolNames([]string{"search_files", "write_file"})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
	}}
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	(&Loop{}).applyTurnSurfacePhase(ctx, sess, req, "artifact_write_phase", "s", "d",
		func() (string, bool, string) { return constrainRequestToolsForArtifactWritePhase(sess, req) })

	if len(req.Tools) != 1 {
		t.Fatalf("the phase was expected to narrow to the write tool; got %#v", req.Tools)
	}
	ev := findEventByType(obs.snapshot(), "turn_surface_tools_mutated")
	if ev == nil {
		t.Fatal("a mid-turn change to the rendered tool set must be recorded")
	}
	if ev.status != "warn" {
		t.Fatalf("status = %q, want warn on a frozen turn: the KV cache is lost", ev.status)
	}
	if ev.details["frozen"] != true || ev.details["tools_before"] != 2 || ev.details["tools_after"] != 1 {
		t.Fatalf("the event must carry the before/after surface size and the frozen flag; got %#v", ev.details)
	}
}

// The other half: a turn that owes an action no tool can perform ends in prose. Without this event
// the turn looks identical to one the model simply chose not to act on.
func TestApplyTurnSurfacePhase_RecordsTheSurfaceGap(t *testing.T) {
	sess := NewSession("sess-frozen-gap", "agent-1", "TestBot")
	sess.SetExpectedArtifactPaths([]string{"tmp/report.md"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})
	sess.SetFrozenToolNames([]string{"search_files"})
	req := &llm.Request{Tools: []llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
	}}
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	(&Loop{}).applyTurnSurfacePhase(ctx, sess, req, "artifact_write_phase", "s", "d",
		func() (string, bool, string) { return constrainRequestToolsForArtifactWritePhase(sess, req) })

	ev := findEventByType(obs.snapshot(), "turn_surface_gap")
	if ev == nil {
		t.Fatal("an unsatisfiable action obligation must be recorded")
	}
	if ev.details["operation_class"] != string(agenttools.OperationArtifactWrite) {
		t.Fatalf("the event must name the operation class the surface could not satisfy; got %#v", ev.details)
	}
	if findEventByType(obs.snapshot(), "turn_surface_tools_mutated") != nil {
		t.Fatal("the frozen tool prefix must not be reported as changed when nothing was changed")
	}
}

func findEventByType(events []observerEvent, eventType string) *observerEvent {
	for i := range events {
		if events[i].eventType == eventType {
			return &events[i]
		}
	}
	return nil
}

// Three sites widen the session surface mid-turn (request_tools, yield-resume, auto-hydrate).
// context_request.go prefers the session's selected defs over the frozen persona defs, so the
// NEXT think pass of this turn renders the wider set and pays the re-prefill. The event must say
// that, or the cost lands on an inference call that did nothing to earn it.
func TestHydrateTurnSurface_RecordsTheNextIterationBreak(t *testing.T) {
	sess := NewSession("sess-hydrate-frozen", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"search_files"})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
	})
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	hydrateTurnSurface(ctx, sess, "request_tools", append(sess.SelectedToolDefs(),
		llm.ToolDef{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}}))

	if len(sess.SelectedToolDefs()) != 2 {
		t.Fatalf("the widened surface must be installed; got %d tools", len(sess.SelectedToolDefs()))
	}
	ev := findEventByType(obs.snapshot(), "turn_surface_tools_mutated")
	if ev == nil {
		t.Fatal("a mid-turn widening of the session surface must be recorded")
	}
	if ev.status != "warn" {
		t.Fatalf("status = %q, want warn on a frozen turn: the KV cache is lost", ev.status)
	}
	if ev.details["scope"] != turnSurfaceScopeNextIteration {
		t.Fatalf("scope = %v, want the next-iteration scope: this request is not the one that pays", ev.details["scope"])
	}
	if ev.details["source"] != "request_tools" || ev.details["frozen"] != true ||
		ev.details["tools_before"] != 1 || ev.details["tools_after"] != 2 {
		t.Fatalf("the event must name the site and carry the before/after size; got %#v", ev.details)
	}
}

// The control. request_tools is called with a tool the surface already holds often enough that a
// recorder which fires on every call would turn the prefix-break count into noise.
func TestHydrateTurnSurface_SilentWhenTheSurfaceDidNotMove(t *testing.T) {
	sess := NewSession("sess-hydrate-noop", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"search_files"})
	defs := []llm.ToolDef{{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}}}
	sess.SetSelectedToolDefs(defs)
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	hydrateTurnSurface(ctx, sess, "request_tools", defs)

	if findEventByType(obs.snapshot(), "turn_surface_tools_mutated") != nil {
		t.Fatal("a hydration that adds nothing breaks no prefix and must not be reported as a change")
	}
}

// WHY: a SEALED frozen surface (one the operator did not give request_tools) refuses the
// auto-hydrate. The catalog band is the whole registry, so without this the model widens any
// frozen surface to any registered tool by naming it, and the freeze holds only until it asks.
// The refusal is recorded because the model sees the same block message either way, and a
// capability-denial RCA must tell an operator-sealed surface from a pruner accident.
//
// This REPLACES the auto-hydrate half of TestBlockToolNotOnSurface_AutoHydrateRecordsThePrefixBreak,
// which asserted that a frozen surface hydrates. The widenable case below keeps that assertion
// for the surface where it still holds.
func TestBlockToolNotOnSurface_SealedFrozenSurfaceRefusesAutoHydrate(t *testing.T) {
	sess := NewSession("sess-autohydrate-sealed", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"search_files"})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
	})
	sess.SetCatalogToolNames([]string{"orchestrate-subagents"})
	reg := NewToolRegistry()
	reg.Register(&agenttools.OrchestrateSubagentsTool{})
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	handled := (&Loop{tools: reg}).blockToolNotOnSurface(ctx, sess,
		llm.ToolCall{ID: "call-1", Function: llm.ToolCallFunc{Name: "orchestrate-subagents"}},
		"orchestrate-subagents")

	if !handled {
		t.Fatal("a sealed frozen surface must block the call, not widen itself to admit it")
	}
	if findEventByType(obs.snapshot(), "turn_surface_tools_mutated") != nil {
		t.Fatal("the refused hydration must not move the rendered tool set")
	}
	ev := findEventByType(obs.snapshot(), "tool_surface_widen_refused")
	if ev == nil {
		t.Fatal("the refusal must be recorded; the model sees the same block message either way")
	}
	if ev.details["site"] != "auto_hydrate" || ev.details["tool_name"] != "orchestrate-subagents" {
		t.Fatalf("the event must name the site and the tool; got %#v", ev.details)
	}
}

// The wiring test. The v1.3.10 auto-hydrate path widens the surface from inside the act guard,
// far from the request assembly, and recorded only that the tool was hydrated. Whether that
// widening moved the rendered tool set was not in the record.
//
// The surface here carries request_tools, which is the operator declaring in OS.toml [toolset]
// that this persona may widen itself. That is what keeps the hydration reachable at all on a
// frozen turn, so the instrumentation this test covers still has a path to exercise.
func TestBlockToolNotOnSurface_AutoHydrateRecordsThePrefixBreak(t *testing.T) {
	sess := NewSession("sess-autohydrate", "agent-1", "TestBot")
	sess.SetFrozenToolNames([]string{"search_files", agenttools.RequestToolsName})
	sess.SetSelectedToolDefs([]llm.ToolDef{
		{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		{Type: "function", Function: llm.ToolFuncDef{Name: agenttools.RequestToolsName}},
	})
	sess.SetCatalogToolNames([]string{"orchestrate-subagents"})
	reg := NewToolRegistry()
	reg.Register(&agenttools.OrchestrateSubagentsTool{})
	obs := &recordingObserver{}
	ctx := llm.WithInferenceObserver(context.Background(), obs)

	handled := (&Loop{tools: reg}).blockToolNotOnSurface(ctx, sess,
		llm.ToolCall{ID: "call-1", Function: llm.ToolCallFunc{Name: "orchestrate-subagents"}},
		"orchestrate-subagents")

	if handled {
		t.Fatal("a catalog tool called directly must be hydrated and allowed to proceed, not blocked")
	}
	ev := findEventByType(obs.snapshot(), "turn_surface_tools_mutated")
	if ev == nil {
		t.Fatal("the auto-hydrate widening must be recorded as a surface change, not only as a hydration")
	}
	if ev.details["source"] != "auto_hydrate" || ev.details["frozen"] != true {
		t.Fatalf("the event must name the auto-hydrate site on a frozen turn; got %#v", ev.details)
	}
}

func TestConstrainRequestToolsForArtifactWritePhase_KeepsReadFileAlongsideWriteTool(t *testing.T) {
	sess := NewSession("sess-read-then-write", "agent-1", "TestBot")
	sess.SetExpectedArtifactPaths([]string{"./b.txt"})
	sess.SetRequiredActionEvidence([]string{string(agenttools.OperationArtifactWrite)})

	req := &llm.Request{
		Tools: []llm.ToolDef{
			{Type: "function", Function: llm.ToolFuncDef{Name: "read_file"}},
			{Type: "function", Function: llm.ToolFuncDef{Name: "write_file"}},
			{Type: "function", Function: llm.ToolFuncDef{Name: "search_files"}},
		},
	}

	_, forced, missing := constrainRequestToolsForArtifactWritePhase(sess, req)
	if !forced {
		t.Fatal("expected artifact-write phase to narrow non-read/non-write tools")
	}
	if missing != "" {
		t.Fatalf("missing = %q, want empty", missing)
	}
	got := make(map[string]bool, len(req.Tools))
	for _, d := range req.Tools {
		got[d.Function.Name] = true
	}
	if !got["read_file"] {
		t.Fatalf("req.Tools = %v, want read_file preserved alongside write_file (#348)", req.Tools)
	}
	if !got["write_file"] {
		t.Fatalf("req.Tools = %v, want write_file preserved", req.Tools)
	}
	if got["search_files"] {
		t.Fatalf("req.Tools = %v, want unrelated search_files narrowed out", req.Tools)
	}
}
