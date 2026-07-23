// direct_turn_completion.go — the one place a direct stage finishes a turn.
//
// The "direct" stages answer a turn from runtime state without inference. Each was written by
// copying the previous one, and the copy carried the completion epilogue with it: store the trace,
// store the diagnostics, complete the task, guard the outcome. Twelve sites across nine files, all
// identical.
//
// The cost is not the repetition, it is that a MISS IS INVISIBLE. Add a diagnostic, a trace field,
// or fix an ordering bug between storeTrace and tasks.Complete, and you have to find all twelve; the
// one you skip still compiles, still returns an Outcome, and still passes its own test.
//
// The Model label had the same shape. Twelve string literals, seven distinct values, no constant --
// and that string is what identifies the turn in persisted telemetry, so a typo silently splits one
// stage's history into two and neither half looks wrong.
package pipeline

import "context"

// Runtime model labels. These are the value of Outcome.Model for turns answered WITHOUT inference,
// and they land in persisted telemetry, so they are identifiers rather than display strings: a typo
// splits one stage's history in two and both halves look plausible.
//
// The "runtime/" prefix is what distinguishes them from a real model name in a query over that
// telemetry -- a row saying `runtime/filesystem` did not call a provider.
const (
	ModelRuntimeFilesystem     = "runtime/filesystem"
	ModelRuntimeToolAction     = "runtime/tool-action"
	ModelRuntimeMemoryIntake   = "runtime/memory-intake"
	ModelRuntimeArtifact       = "runtime/artifact"
	ModelRuntimeArtifactPolicy = "runtime/artifact-policy"
	ModelRuntimeInspection     = "runtime/inspection"
	ModelRuntimeScheduler      = "runtime/scheduler"
)

// completeDirectTurn finalizes a turn a direct stage answered, and is the only place that sequence
// lives.
//
// The ORDER is load-bearing and is why this is a function rather than a documented convention:
// the trace and the diagnostics are stored before the task is completed, so a reader querying a
// completed task always finds its instrumentation already there. Reversing them leaves a window
// where a task reads complete with nothing recorded against it.
func (p *Pipeline) completeDirectTurn(ctx context.Context, pc *pipelineContext, content, model string) (*Outcome, error) {
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     model,
	}), nil
}
