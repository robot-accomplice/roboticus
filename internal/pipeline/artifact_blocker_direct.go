package pipeline

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

var directArtifactUnderPathRE = regexp.MustCompile(`(?i)\bunder\s+((?:(?:[a-z]:)?[\\/]|/)[^\s,.;)]+)`)

func parseDirectArtifactDestination(prompt string) (string, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if !strings.Contains(lower, "create") || !strings.Contains(lower, "markdown") {
		return "", false
	}
	match := directArtifactUnderPathRE.FindStringSubmatch(prompt)
	if len(match) < 2 {
		return "", false
	}
	root := strings.Trim(strings.TrimSpace(match[1]), "`'\".,)")
	name := requestedMarkdownFilename(prompt)
	if name == "" {
		return root, true
	}
	return filepath.Join(root, name), true
}

func requestedMarkdownFilename(prompt string) string {
	fields := strings.Fields(prompt)
	for _, field := range fields {
		candidate := strings.Trim(field, "`'\".,:;()[]{}")
		if strings.HasSuffix(strings.ToLower(candidate), ".md") {
			return artifactBaseName(candidate)
		}
	}
	return ""
}

func (p *Pipeline) stageArtifactBlockedDestinationDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("artifact_blocked_destination_direct")
	if looksLikeArtifactWriteRetryTurn(pc.storedContent) {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	target, ok := parseDirectArtifactDestination(pc.content)
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for artifact blocker proof")
	}
	_, err := agenttools.ResolvePath(target, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err == nil {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	input := mustJSON(map[string]string{"path": target})
	output := "Error: artifact write blocked by path policy: " + err.Error()
	if recErr := p.recordDirectToolExecution(ctx, pc, "write_file", input, output, "error", 0); recErr != nil {
		pc.tr.EndSpan("error")
		return nil, recErr
	}
	content := "Blocked: no file or note has been verified as written at " + target + " because the destination is outside the allowed paths list. No artifact was created."
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("target", target)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("artifact_blocked_destination_direct", "ok",
			"artifact write blocked before model inference",
			"The pipeline detected that the requested artifact destination is outside the allowed filesystem policy and returned a concrete blocker without allowing a model to claim success.",
			map[string]any{"target": target, "error": err.Error()},
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	// Assistant reply is persisted centrally in Run via persistDirectStageReply.
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc.cfg, pc.session, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/artifact-policy",
	}), nil
}
