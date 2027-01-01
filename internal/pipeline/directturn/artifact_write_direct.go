package directturn

import (
	"context"
	"fmt"
	"strings"
	"time"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline/artifacts"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/session"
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
func parseDirectArtifactWriteIntent(prompt string, _ *session.Session) (directArtifactWriteIntent, bool) {
	lower := strings.ToLower(prompt)
	if len(artifacts.ExpectedSourceURLs(prompt)) > 0 {
		return directArtifactWriteIntent{}, false
	}
	specs := artifacts.ParseExpectedArtifactSpecs(prompt)
	paths := expectedArtifactSpecPaths(specs)
	if len(paths) != 1 {
		return directArtifactWriteIntent{}, false
	}
	isWrite := turntext.ContainsAny(lower, []string{"create", "write", "retry", "try again"}...)
	isArtifact := turntext.ContainsAny(lower, []string{"markdown", ".md", "file", "note", "artifact", "document", "explicit path"}...)
	if !isWrite || !isArtifact {
		return directArtifactWriteIntent{}, false
	}
	exact := expectedArtifactExactContentForPath(specs, paths[0])
	if strings.TrimSpace(exact) == "" {
		return directArtifactWriteIntent{}, false
	}
	return directArtifactWriteIntent{Path: paths[0], ExactContent: exact}, true
}

func expectedArtifactSpecPaths(specs []artifacts.ExpectedArtifactSpec) []string {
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

func expectedArtifactExactContentForPath(specs []artifacts.ExpectedArtifactSpec, path string) string {
	key := strings.ToLower(strings.TrimSpace(path))
	for _, spec := range specs {
		if strings.ToLower(strings.TrimSpace(spec.Path)) == key {
			return spec.ExactContent
		}
	}
	return ""
}

func (rt Runtime) StageArtifactWriteDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageArtifactWriteDirect)
	intent, ok := parseDirectArtifactWriteIntent(t.StoredContent, t.Session)
	if !ok {
		intent, ok = parseDirectArtifactWriteIntent(t.Content, t.Session)
	}
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	// Parity with policy.pathProtectionRule (#451): decline protected destinations
	// (.env, roboticus.toml, wallet.json, traversal) so the turn falls through to the
	// governed policy engine instead of writing them directly.
	if decision := policy.CheckProtectedPath(intent.Path); decision.Denied() {
		t.Trace.Annotate("policy_denied_rule", decision.Rule)
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for artifact write proof")
	}
	content := intent.ExactContent
	tctx := &agenttools.Context{
		SessionID:             t.Session.ID,
		AgentID:               t.Session.AgentID,
		AgentName:             t.Session.AgentName,
		Workspace:             t.Session.Workspace,
		DestinationRoot:       t.Session.DestinationTargetRoot(),
		ExpectedArtifactPaths: t.Session.ExpectedArtifactPaths(),
		AllowedPaths:          t.Session.AllowedPaths,
		Store:                 db.QuerierOrNil(rt.Store),
	}
	input := MustJSON(map[string]string{"path": intent.Path, "content": content})
	start := time.Now()
	result, err := (&agenttools.WriteFileTool{}).Execute(ctx, input, tctx)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		_ = rt.recordDirectToolExecution(ctx, t, "write_file", input, "Error: "+err.Error(), "error", duration)
		t.Trace.EndSpan("error")
		return nil, err
	}
	if err := rt.recordDirectToolExecution(ctx, t, "write_file", input, result.Output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("artifact_path", intent.Path)
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		t.Diag.IncrementSummaryCounter("tool_call_count", 1)
		t.Diag.RecordEvent("artifact_write_direct", "ok",
			"artifact request executed by runtime",
			"The pipeline executed a fully specified artifact-write request through the canonical write tool and recorded typed proof before finalizing.",
			map[string]any{"path": intent.Path},
		)
	}
	out := fmt.Sprintf("Created `%s` with the exact content you specified (typed artifact-write proof recorded).", intent.Path)
	// Assistant reply is persisted centrally in Run via persistDirectStageReply.
	return &Reply{Content: out, Model: ModelRuntimeArtifact}, nil
}
