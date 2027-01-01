package directturn

import (
	"context"
	"path/filepath"
	"regexp"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/artifacts"
	"roboticus/internal/pipeline/trace"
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
			return artifacts.ArtifactBaseName(candidate)
		}
	}
	return ""
}

func (rt Runtime) StageArtifactBlockedDestinationDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageArtifactBlockedDestinationDirect)
	if artifacts.LooksLikeArtifactWriteRetryTurn(t.StoredContent) {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	target, ok := parseDirectArtifactDestination(t.Content)
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for artifact blocker proof")
	}
	_, err := agenttools.ResolvePath(target, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err == nil {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	input := MustJSON(map[string]string{"path": target})
	output := "Error: artifact write blocked by path policy: " + err.Error()
	if recErr := rt.recordDirectToolExecution(ctx, t, "write_file", input, output, "error", 0); recErr != nil {
		t.Trace.EndSpan("error")
		return nil, recErr
	}
	content := "Blocked: no file or note has been verified as written at " + target + " because the destination is outside the allowed paths list. No artifact was created."
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("target", target)
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		t.Diag.RecordEvent("artifact_blocked_destination_direct", "ok",
			"artifact write blocked before model inference",
			"The pipeline detected that the requested artifact destination is outside the allowed filesystem policy and returned a concrete blocker without allowing a model to claim success.",
			map[string]any{"target": target, "error": err.Error()},
		)
	}
	// Assistant reply is persisted centrally in Run via persistDirectStageReply.
	return &Reply{Content: content, Model: ModelRuntimeArtifactPolicy}, nil
}
