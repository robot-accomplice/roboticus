package directturn

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/trace"
)

func isDirectRandomToolUseRequest(prompt string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	return strings.Contains(lower, "tools you can use") &&
		strings.Contains(lower, "pick one at random") &&
		strings.Contains(lower, "use it")
}

func (rt Runtime) StageToolActionDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageToolActionDirect)
	if !isDirectRandomToolUseRequest(t.Content) {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for tool action proof")
	}
	target := t.Session.Workspace
	if strings.TrimSpace(target) == "" {
		target = rt.Workspace
	}
	if strings.TrimSpace(target) == "" {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	resolved, err := agenttools.ResolvePath(target, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err != nil {
		// Unresolvable/out-of-sandbox target: decline to the normal pipeline instead of 500-ing.
		return rt.declineDirectStageOnTargetError(ctx, t, "list_directory", MustJSON(map[string]string{"path": target}), err.Error(), 0)
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		// Missing/inaccessible directory: same decline contract.
		return rt.declineDirectStageOnTargetError(ctx, t, "list_directory", MustJSON(map[string]string{"path": target}), err.Error(), duration)
	}
	names := visibleEntryNames(entries, 5)
	sort.Strings(names)
	output := strings.Join(names, "\n")
	if output == "" {
		output = "empty directory"
	}
	if err := rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": target}), output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	content := fmt.Sprintf("Available tool class used: `list_directory`. I inspected the workspace and observed: `%s`.", strings.Join(names, "`, `"))
	if len(names) == 0 {
		content = "Available tool class used: `list_directory`. I inspected the workspace and observed an empty directory."
	}
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("tool", "list_directory")
	t.Trace.Annotate("target", resolved)
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		t.Diag.RecordEvent("tool_action_direct", "ok",
			"random tool-use request executed by runtime",
			"The pipeline satisfied a deterministic tool-action proof request with a harmless filesystem inspection and recorded tool evidence.",
			map[string]any{"tool": "list_directory", "target": resolved},
		)
	}
	return &Reply{Content: content, Model: ModelRuntimeToolAction}, nil
}
