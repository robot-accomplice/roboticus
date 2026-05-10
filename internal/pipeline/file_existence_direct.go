package pipeline

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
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
	for _, candidate := range extractInspectionPathCandidates(prompt) {
		if strings.TrimSpace(candidate) != "" {
			return candidate, true
		}
	}
	return "", false
}

func (p *Pipeline) stageFileExistenceDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("file_existence_direct")
	target, ok := parseDirectFileExistenceTarget(pc.content)
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for file existence proof")
	}
	resolved, err := agenttools.ResolvePath(target, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		output := "Error: " + err.Error()
		_ = p.recordDirectToolExecution(ctx, pc, "read_file", mustJSON(map[string]string{"path": target}), output, "error", 0)
		content := fmt.Sprintf("The file `%s` could not be checked because path policy blocked access: %s.", target, err)
		return p.finishDirectFileExistence(ctx, pc, target, "", content, false)
	}
	start := time.Now()
	info, err := os.Stat(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		output := "missing: " + resolved + " (" + err.Error() + ")"
		_ = p.recordDirectToolExecution(ctx, pc, "read_file", mustJSON(map[string]string{"path": target}), output, "error", duration)
		content := fmt.Sprintf("Observed result: `%s` does not exist; the filesystem returned `%s`.", target, err.Error())
		return p.finishDirectFileExistence(ctx, pc, target, resolved, content, false)
	}
	kind := "file"
	if info.IsDir() {
		kind = "directory"
	}
	output := fmt.Sprintf("exists: %s (%s)", resolved, kind)
	if err := p.recordDirectToolExecution(ctx, pc, "read_file", mustJSON(map[string]string{"path": target}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	content := fmt.Sprintf("Observed result: `%s` exists as a %s.", target, kind)
	return p.finishDirectFileExistence(ctx, pc, target, resolved, content, true)
}

func (p *Pipeline) finishDirectFileExistence(ctx context.Context, pc *pipelineContext, target, resolved, content string, success bool) (*Outcome, error) {
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("target", target)
	pc.tr.Annotate("resolved", resolved)
	pc.tr.Annotate("success", success)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("file_existence_direct", "ok",
			"file existence request resolved by runtime",
			"The pipeline resolved an explicit file-existence check and recorded filesystem proof before model inference.",
			map[string]any{"target": target, "resolved": resolved, "success": success},
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc.cfg, pc.session, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/filesystem",
	}), nil
}
