package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
)

type directArtifactWriteIntent struct {
	Path         string
	ExactContent string
}

// parseDirectArtifactWriteIntent matches ONLY a verbatim-content artifact
// contract: a single explicit path AND exact content the operator specified.
// Writing specified bytes to a specified path is a deterministic transform
// (code answers — Rule 6). When the content is NOT specified, drafting the
// artifact body is model work, so this stage declines and the turn proceeds to
// inference rather than short-circuiting to a hardcoded template (the prior
// behavior baked operator-specific prose — a Acme interview-prep note — into
// the engine).
func parseDirectArtifactWriteIntent(prompt string, _ *Session) (directArtifactWriteIntent, bool) {
	lower := strings.ToLower(prompt)
	if len(ExpectedSourceURLs(prompt)) > 0 {
		return directArtifactWriteIntent{}, false
	}
	specs := ParseExpectedArtifactSpecs(prompt)
	paths := expectedArtifactSpecPaths(specs)
	if len(paths) != 1 {
		return directArtifactWriteIntent{}, false
	}
	isWrite := shortcutContainsAny(lower, []string{"create", "write", "retry", "try again"})
	isArtifact := shortcutContainsAny(lower, []string{"markdown", ".md", "file", "note", "artifact", "document", "explicit path"})
	if !isWrite || !isArtifact {
		return directArtifactWriteIntent{}, false
	}
	exact := expectedArtifactExactContentForPath(specs, paths[0])
	if strings.TrimSpace(exact) == "" {
		return directArtifactWriteIntent{}, false
	}
	return directArtifactWriteIntent{Path: paths[0], ExactContent: exact}, true
}

func expectedArtifactSpecPaths(specs []ExpectedArtifactSpec) []string {
	seen := map[string]struct{}{}
	var paths []string
	for _, spec := range specs {
		path := strings.TrimSpace(spec.Path)
		if path == "" {
			continue
		}
		key := strings.ToLower(path)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		paths = append(paths, path)
	}
	return paths
}

func expectedArtifactExactContentForPath(specs []ExpectedArtifactSpec, path string) string {
	key := strings.ToLower(strings.TrimSpace(path))
	for _, spec := range specs {
		if strings.ToLower(strings.TrimSpace(spec.Path)) == key {
			return spec.ExactContent
		}
	}
	return ""
}

func (p *Pipeline) stageArtifactWriteDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("artifact_write_direct")
	intent, ok := parseDirectArtifactWriteIntent(pc.storedContent, pc.session)
	if !ok {
		intent, ok = parseDirectArtifactWriteIntent(pc.content, pc.session)
	}
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for artifact write proof")
	}
	content := intent.ExactContent
	tctx := &agenttools.Context{
		SessionID:             pc.session.ID,
		AgentID:               pc.session.AgentID,
		AgentName:             pc.session.AgentName,
		Workspace:             pc.session.Workspace,
		DestinationRoot:       pc.session.DestinationTargetRoot(),
		ExpectedArtifactPaths: pc.session.ExpectedArtifactPaths(),
		AllowedPaths:          pc.session.AllowedPaths,
		Store:                 db.QuerierOrNil(p.store),
	}
	input := mustJSON(map[string]string{"path": intent.Path, "content": content})
	start := time.Now()
	result, err := (&agenttools.WriteFileTool{}).Execute(ctx, input, tctx)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "write_file", input, "Error: "+err.Error(), "error", duration)
		pc.tr.EndSpan("error")
		return nil, err
	}
	if err := p.recordDirectToolExecution(ctx, pc, "write_file", input, result.Output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("artifact_path", intent.Path)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.IncrementSummaryCounter("tool_call_count", 1)
		pc.dr.RecordEvent("artifact_write_direct", "ok",
			"artifact request executed by runtime",
			"The pipeline executed a fully specified artifact-write request through the canonical write tool and recorded typed proof before finalizing.",
			map[string]any{"path": intent.Path},
		)
	}
	out := fmt.Sprintf("Created `%s` with the exact content you specified (typed artifact-write proof recorded).", intent.Path)
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	// Assistant reply is persisted centrally in Run via persistDirectStageReply.
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc.cfg, pc.session, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   out,
		Model:     "runtime/artifact",
	}), nil
}
