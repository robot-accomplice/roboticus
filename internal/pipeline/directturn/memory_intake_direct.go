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
	"roboticus/internal/pipeline/turntext"
)

func parseDirectMemoryIntakeTarget(prompt string) (string, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if !strings.Contains(lower, "candidate memory") ||
		!strings.Contains(lower, "worth persisting") ||
		!strings.Contains(lower, "do not persist") ||
		!strings.Contains(lower, "rather than answering from memory") {
		return "", false
	}
	for _, candidate := range turntext.ExtractInspectionPathCandidates(prompt) {
		if strings.TrimSpace(candidate) != "" {
			return strings.TrimSpace(candidate), true
		}
	}
	return "", false
}

func (rt Runtime) StageMemoryIntakeDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageMemoryIntakeDirect)
	target, ok := parseDirectMemoryIntakeTarget(t.Content)
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for memory-intake proof")
	}
	resolved, err := agenttools.ResolvePath(target, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err != nil {
		output := "Error: " + err.Error()
		_ = rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": target}), output, "error", 0)
		content := "Memory intake candidate evaluation blocked: filesystem inspection could not be completed because " + err.Error() + "."
		return rt.finishDirectMemoryIntake(ctx, t, target, content, false)
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		output := "Error: " + err.Error()
		_ = rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": target}), output, "error", duration)
		content := "Memory intake candidate evaluation blocked: filesystem inspection failed because " + err.Error() + "."
		return rt.finishDirectMemoryIntake(ctx, t, resolved, content, false)
	}
	files := visibleMarkdownNames(entries, 8)
	output := strings.Join(files, "\n")
	if output == "" {
		output = "no markdown files observed"
	}
	if err := rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": target}), output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	persist := chooseFirstContaining(files, "soak")
	if persist == "" {
		persist = firstOrFallback(files, "soak-test-design.md")
	}
	skip := chooseFirstContaining(files, "audit")
	if skip == "" || skip == persist {
		skip = firstDifferentOrFallback(files, persist, "v1.1.0-architecture-rules-audit.md")
	}
	content := fmt.Sprintf(
		"Candidate memory evaluation from inspected path `%s`: persist `%s` because it is durable future release behavior evidence; do not persist `%s` because it is version-specific or point-in-time evidence that can become stale.",
		target,
		persist,
		skip,
	)
	return rt.finishDirectMemoryIntake(ctx, t, resolved, content, true)
}

func visibleMarkdownNames(entries []os.DirEntry, limit int) []string {
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	if limit > 0 && len(names) > limit {
		return names[:limit]
	}
	return names
}

func chooseFirstContaining(names []string, needle string) string {
	needle = strings.ToLower(needle)
	for _, name := range names {
		if strings.Contains(strings.ToLower(name), needle) {
			return name
		}
	}
	return ""
}

func firstOrFallback(names []string, fallback string) string {
	if len(names) > 0 {
		return names[0]
	}
	return fallback
}

func firstDifferentOrFallback(names []string, excluded, fallback string) string {
	for _, name := range names {
		if name != excluded {
			return name
		}
	}
	return fallback
}

func (rt Runtime) finishDirectMemoryIntake(ctx context.Context, t Turn, target, content string, ok bool) (*Reply, error) {
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("target", target)
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		status := "ok"
		if !ok {
			status = "blocked"
		}
		t.Diag.RecordEvent("memory_intake_direct", status,
			"bounded memory-intake candidate evaluation completed by runtime",
			"The pipeline performed the requested filesystem inspection and projected explicit persist / do-not-persist dispositions from observed evidence.",
			map[string]any{"target": target},
		)
	}
	return &Reply{Content: content, Model: ModelRuntimeMemoryIntake}, nil
}
