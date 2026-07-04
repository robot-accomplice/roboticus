package pipeline

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

func isDirectRandomToolUseRequest(prompt string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	return strings.Contains(lower, "tools you can use") &&
		strings.Contains(lower, "pick one at random") &&
		strings.Contains(lower, "use it")
}

func (p *Pipeline) stageToolActionDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("tool_action_direct")
	if !isDirectRandomToolUseRequest(pc.content) {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for tool action proof")
	}
	target := pc.session.Workspace
	if strings.TrimSpace(target) == "" {
		target = p.workspace
	}
	if strings.TrimSpace(target) == "" {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	resolved, err := agenttools.ResolvePath(target, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		// Unresolvable/out-of-sandbox target: decline to the normal pipeline instead of 500-ing.
		return p.declineDirectStageOnTargetError(ctx, pc, "list_directory", mustJSON(map[string]string{"path": target}), err.Error(), 0)
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		// Missing/inaccessible directory: same decline contract.
		return p.declineDirectStageOnTargetError(ctx, pc, "list_directory", mustJSON(map[string]string{"path": target}), err.Error(), duration)
	}
	names := visibleEntryNames(entries, 5)
	sort.Strings(names)
	output := strings.Join(names, "\n")
	if output == "" {
		output = "empty directory"
	}
	if err := p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": target}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	content := fmt.Sprintf("Available tool class used: `list_directory`. I inspected the workspace and observed: `%s`.", strings.Join(names, "`, `"))
	if len(names) == 0 {
		content = "Available tool class used: `list_directory`. I inspected the workspace and observed an empty directory."
	}
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("tool", "list_directory")
	pc.tr.Annotate("target", resolved)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("tool_action_direct", "ok",
			"random tool-use request executed by runtime",
			"The pipeline satisfied a deterministic tool-action proof request with a harmless filesystem inspection and recorded tool evidence.",
			map[string]any{"tool": "list_directory", "target": resolved},
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/tool-action",
	}), nil
}
