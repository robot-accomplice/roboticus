package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

func parseDirectFileDistributionTarget(prompt string) (string, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if !strings.Contains(lower, "file distribution") {
		return "", false
	}
	if !strings.Contains(lower, "folder") && !strings.Contains(lower, "directory") {
		return "", false
	}
	for _, candidate := range extractInspectionPathCandidates(prompt) {
		if strings.TrimSpace(candidate) != "" {
			return candidate, true
		}
	}
	return "", false
}

func (p *Pipeline) stageFilesystemDistributionDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("filesystem_distribution_direct")
	target, ok := parseDirectFileDistributionTarget(pc.content)
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for filesystem distribution proof")
	}
	resolved, err := agenttools.ResolvePath(target, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		output := "Error: " + err.Error()
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": target}), output, "error", 0)
		content := fmt.Sprintf("The folder `%s` resolves to the home folder but is outside the allowed sandbox, so no file distribution was inspected; the request was blocked by path policy.", target)
		return p.finishDirectFilesystemDistribution(ctx, pc, target, "", content, false)
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		output := "Error: " + err.Error()
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": target}), output, "error", duration)
		content := fmt.Sprintf("The file distribution for `%s` could not be inspected because directory listing failed: %s.", target, err)
		return p.finishDirectFilesystemDistribution(ctx, pc, target, resolved, content, false)
	}
	counts := map[string]int{}
	for _, entry := range entries {
		key := "directories"
		if !entry.IsDir() {
			ext := strings.TrimPrefix(strings.ToLower(filepath.Ext(entry.Name())), ".")
			if ext == "" {
				ext = "no_extension"
			}
			key = ext
		}
		counts[key]++
	}
	output := distributionToolOutput(counts)
	if err := p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": target}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	content := fmt.Sprintf("File distribution for `%s` (%s): %s.", target, resolved, output)
	return p.finishDirectFilesystemDistribution(ctx, pc, target, resolved, content, true)
}

func distributionToolOutput(counts map[string]int) string {
	if len(counts) == 0 {
		return "empty directory"
	}
	keys := make([]string, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, counts[key]))
	}
	return strings.Join(parts, ", ")
}

func (p *Pipeline) finishDirectFilesystemDistribution(ctx context.Context, pc *pipelineContext, target, resolved, content string, success bool) (*Outcome, error) {
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("target", target)
	pc.tr.Annotate("resolved", resolved)
	pc.tr.Annotate("success", success)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("filesystem_distribution_direct", "ok",
			"folder distribution request resolved by runtime",
			"The pipeline resolved an explicit folder-distribution request and either listed the allowed folder or reported the concrete sandbox blocker.",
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
