package directturn

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turntext"
)

var directFileExistenceRE = regexp.MustCompile(`(?i)\bcheck\s+whether\s+(.+?)\s+exists\b`)

func parseDirectFileExistenceTarget(prompt string) (string, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if !strings.Contains(lower, "check whether") || !strings.Contains(lower, "exists") {
		return "", false
	}
	if !strings.Contains(lower, "do the check now") && !strings.Contains(lower, "observed result") {
		return "", false
	}
	if match := directFileExistenceRE.FindStringSubmatch(prompt); len(match) == 2 {
		candidate := strings.Trim(strings.TrimSpace(match[1]), "`'\"")
		if candidate != "" {
			return candidate, true
		}
	}
	for _, candidate := range turntext.ExtractInspectionPathCandidates(prompt) {
		if strings.TrimSpace(candidate) != "" {
			return candidate, true
		}
	}
	return "", false
}

func (rt Runtime) StageFileExistenceDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageFileExistenceDirect)
	target, ok := parseDirectFileExistenceTarget(t.Content)
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for file existence proof")
	}
	resolved, err := agenttools.ResolvePath(target, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err != nil {
		output := "Error: " + err.Error()
		_ = rt.recordDirectToolExecution(ctx, t, "read_file", MustJSON(map[string]string{"path": target}), output, "error", 0)
		content := fmt.Sprintf("The file `%s` could not be checked because path policy blocked access: %s.", target, err)
		return rt.finishDirectFileExistence(ctx, t, target, "", content, false)
	}
	start := time.Now()
	info, err := os.Stat(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		output := "missing: " + resolved + " (" + err.Error() + ")"
		_ = rt.recordDirectToolExecution(ctx, t, "read_file", MustJSON(map[string]string{"path": target}), output, "error", duration)
		content := fmt.Sprintf("Observed result: `%s` does not exist; the filesystem returned `%s`.", target, err.Error())
		return rt.finishDirectFileExistence(ctx, t, target, resolved, content, false)
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
	}
	output := fmt.Sprintf("exists: %s (%s)", resolved, kind)
	if err := rt.recordDirectToolExecution(ctx, t, "read_file", MustJSON(map[string]string{"path": target}), output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	content := fmt.Sprintf("Observed result: `%s` exists as a %s.", target, kind)
	return rt.finishDirectFileExistence(ctx, t, target, resolved, content, true)
}

func (rt Runtime) finishDirectFileExistence(ctx context.Context, t Turn, target, resolved, content string, success bool) (*Reply, error) {
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("target", target)
	t.Trace.Annotate("resolved", resolved)
	t.Trace.Annotate("success", success)
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		t.Diag.RecordEvent("file_existence_direct", "ok",
			"file existence request resolved by runtime",
			"The pipeline resolved an explicit file-existence check and recorded filesystem proof before model inference.",
			map[string]any{"target": target, "resolved": resolved, "success": success},
		)
	}
	return &Reply{Content: content, Model: ModelRuntimeFilesystem}, nil
}
