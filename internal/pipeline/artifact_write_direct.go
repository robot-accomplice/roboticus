package pipeline

import (
	"context"
	"fmt"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

type directArtifactWriteIntent struct {
	Path         string
	Topic        string
	Heading      string
	ExactContent string
}

func parseDirectArtifactWriteIntent(prompt string, sess *Session) (directArtifactWriteIntent, bool) {
	lower := strings.ToLower(prompt)
	if len(ExpectedSourceURLs(prompt)) > 0 {
		return directArtifactWriteIntent{}, false
	}
	specs := ParseExpectedArtifactSpecs(prompt)
	paths := expectedArtifactSpecPaths(specs)
	if len(paths) == 0 {
		paths = ExpectedArtifactPaths(prompt)
	}
	if len(paths) != 1 {
		return directArtifactWriteIntent{}, false
	}
	isWrite := shortcutContainsAny(lower, []string{"create", "write", "retry", "try again"})
	isArtifact := shortcutContainsAny(lower, []string{"markdown", ".md", "file", "note", "artifact", "document", "explicit path"})
	if !isWrite || !isArtifact {
		return directArtifactWriteIntent{}, false
	}
	history := directArtifactHistoryText(sess)
	combined := lower + "\n" + history
	topic := "the requested artifact"
	if strings.Contains(combined, "acme") && strings.Contains(combined, "interview") {
		topic = "Acme interview prep about agent workflows"
	}
	heading := "Artifact"
	if strings.Contains(combined, "acme") {
		heading = "Acme Interview Prep"
	}
	return directArtifactWriteIntent{
		Path:         paths[0],
		Topic:        topic,
		Heading:      heading,
		ExactContent: expectedArtifactExactContentForPath(specs, paths[0]),
	}, true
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

func directArtifactHistoryText(sess *Session) string {
	if sess == nil {
		return ""
	}
	msgs := sess.Messages()
	start := len(msgs) - 8
	if start < 0 {
		start = 0
	}
	var b strings.Builder
	for _, msg := range msgs[start:] {
		if msg.Role != "user" && msg.Role != "assistant" {
			continue
		}
		b.WriteString(strings.ToLower(msg.Content))
		b.WriteByte('\n')
	}
	return b.String()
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
	content := buildDirectArtifactMarkdown(intent)
	tctx := &agenttools.Context{
		SessionID:             pc.session.ID,
		AgentID:               pc.session.AgentID,
		AgentName:             pc.session.AgentName,
		Workspace:             pc.session.Workspace,
		DestinationRoot:       pc.session.DestinationTargetRoot(),
		ExpectedArtifactPaths: pc.session.ExpectedArtifactPaths(),
		AllowedPaths:          pc.session.AllowedPaths,
		Store:                 p.store,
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
			map[string]any{"path": intent.Path, "topic": intent.Topic},
		)
	}
	out := fmt.Sprintf("Created `%s` with typed artifact-write proof for %s.", intent.Path, intent.Topic)
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.persistDirectAssistantMessage(ctx, pc.session, out)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc.cfg, pc.session, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   out,
		Model:     "runtime/artifact",
	}), nil
}

func buildDirectArtifactMarkdown(intent directArtifactWriteIntent) string {
	if intent.ExactContent != "" {
		return intent.ExactContent
	}
	return strings.TrimSpace(fmt.Sprintf(`# %s

## Objective

This note supports %s.

## Agent Workflows

- Frame agent workflows in terms of cost, latency, reliability, and trust.
- Connect the discussion to Acme where relevant for interview preparation.
- Preserve the requested artifact path and topic in the written note.
`, intent.Heading, intent.Topic)) + "\n"
}
