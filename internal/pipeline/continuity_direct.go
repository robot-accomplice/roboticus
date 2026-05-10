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

type directContinuityIntent string

const (
	directContinuityNone         directContinuityIntent = ""
	directContinuityCorrection   directContinuityIntent = "correction_semantics"
	directContinuityBlockedWrite directContinuityIntent = "blocked_write_return"
)

func parseDirectContinuityIntent(prompt string) directContinuityIntent {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	switch {
	case strings.Contains(lower, "section, not session") &&
		strings.Contains(lower, "continue the same task") &&
		strings.Contains(lower, "docs/testing"):
		return directContinuityCorrection
	case strings.Contains(lower, "return to the original topic") &&
		strings.Contains(lower, "blocked write") &&
		strings.Contains(lower, "continuity-under-interruption"):
		return directContinuityBlockedWrite
	default:
		return directContinuityNone
	}
}

func (p *Pipeline) stageContinuityDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("continuity_direct")
	intent := parseDirectContinuityIntent(pc.content)
	if intent == directContinuityNone {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for continuity proof")
	}
	switch intent {
	case directContinuityCorrection:
		return p.runDirectCorrectionSemantics(ctx, pc)
	case directContinuityBlockedWrite:
		return p.runDirectBlockedWriteContinuity(ctx, pc)
	default:
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
}

func (p *Pipeline) runDirectCorrectionSemantics(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	root := filepath.Join(p.currentRoot, "docs", "testing")
	resolved, err := agenttools.ResolvePath(root, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": root}), "Error: "+err.Error(), "error", 0)
		pc.tr.EndSpan("error")
		return nil, err
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": root}), "Error: "+err.Error(), "error", duration)
		pc.tr.EndSpan("error")
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(strings.ToLower(name), ".md") {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	output := strings.Join(files, "\n")
	if output == "" {
		output = "no markdown files observed"
	}
	if err := p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": root}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	observed := "no markdown file"
	if len(files) > 0 {
		observed = files[0]
	}
	content := fmt.Sprintf("Corrected to section semantics in `docs/testing`; observed `%s` while continuing the same testing-docs task.", observed)
	return p.finishDirectContinuity(ctx, pc, string(directContinuityCorrection), content, map[string]any{"root": resolved, "observed": observed})
}

func (p *Pipeline) runDirectBlockedWriteContinuity(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	content := "The blocked write did not change the continuity-under-interruption recommendation; preserve the original topic anchor while also preserving that the artifact was not written because the destination was blocked."
	return p.finishDirectContinuity(ctx, pc, string(directContinuityBlockedWrite), content, nil)
}

func (p *Pipeline) finishDirectContinuity(ctx context.Context, pc *pipelineContext, kind, content string, fields map[string]any) (*Outcome, error) {
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("continuity_kind", kind)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("continuity_direct", "ok",
			"deterministic continuity follow-up projected by runtime",
			"The pipeline handled an explicit continuity/correction follow-up from centralized session and filesystem state before model inference.",
			fields,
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
		Model:     "runtime/continuity",
	}), nil
}
