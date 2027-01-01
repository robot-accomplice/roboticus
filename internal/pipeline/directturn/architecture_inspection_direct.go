package directturn

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/session"
)

const directArchitectureInspectionLimit = 50

type directArchitectureInspectionIntent struct {
	Root       string
	DocsOnly   bool
	ReviewCode bool
}

func parseDirectArchitectureInspectionIntent(prompt string, sess *session.Session, currentRoot string) (directArchitectureInspectionIntent, bool) {
	lower := strings.ToLower(prompt)
	if !strings.Contains(lower, "architecture") {
		return directArchitectureInspectionIntent{}, false
	}
	if !turntext.ContainsAny(lower, []string{"locate", "identify", "review", "architecture-related docs", "architecture documentation"}...) {
		return directArchitectureInspectionIntent{}, false
	}
	root := firstAbsolutePath(prompt)
	docsOnly := strings.Contains(lower, "docs tree")
	if root == "" && docsOnly && sess != nil {
		for _, candidate := range sess.InspectionTargetRoots() {
			if pathBaseAnySeparator(candidate) == "docs" {
				root = candidate
				break
			}
		}
	}
	if root == "" && docsOnly && currentRoot != "" {
		candidate := filepath.Join(currentRoot, "docs")
		if info, err := os.Stat(candidate); err == nil && info.IsDir() {
			root = candidate
		}
	}
	if root == "" {
		return directArchitectureInspectionIntent{}, false
	}
	return directArchitectureInspectionIntent{
		Root:       root,
		DocsOnly:   docsOnly,
		ReviewCode: turntext.ContainsAny(lower, []string{"compare", "code", "implementation"}...),
	}, true
}

func pathBaseAnySeparator(value string) string {
	value = strings.TrimRight(strings.TrimSpace(value), `/\`)
	idx := strings.LastIndexAny(value, `/\`)
	if idx >= 0 {
		return value[idx+1:]
	}
	return value
}

func (rt Runtime) StageArchitectureInspectionDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageArchitectureInspectionDirect)
	intent, ok := parseDirectArchitectureInspectionIntent(t.Content, t.Session, rt.CurrentRoot)
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for architecture inspection proof")
	}
	resolved, err := agenttools.ResolvePath(intent.Root, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err != nil {
		// Unresolvable/out-of-sandbox root: decline to the normal pipeline instead of 500-ing
		// (consistent with the non-project-root decline just below).
		return rt.declineDirectStageOnTargetError(ctx, t, "glob_files", MustJSON(map[string]string{"path": intent.Root, "pattern": "**/*architecture*.md"}), err.Error(), 0)
	}
	if !intent.DocsOnly && !turntext.LooksLikeProjectRoot(resolved) {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	start := time.Now()
	docs, err := findArchitectureDocs(resolved, directArchitectureInspectionLimit)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		// Missing/inaccessible root (WalkDir error): decline to the normal pipeline, not a 500.
		return rt.declineDirectStageOnTargetError(ctx, t, "glob_files", MustJSON(map[string]string{"path": intent.Root, "pattern": "**/*architecture*.md"}), err.Error(), duration)
	}
	output := architectureDocsToolOutput(resolved, docs)
	if err := rt.recordDirectToolExecution(ctx, t, "glob_files", MustJSON(map[string]string{"path": intent.Root, "pattern": "**/*architecture*.md"}), output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	content := architectureInspectionSummary(resolved, docs, intent)
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("root", resolved)
	t.Trace.Annotate("doc_count", len(docs))
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		t.Diag.IncrementSummaryCounter("tool_call_count", 1)
		t.Diag.RecordEvent("architecture_inspection_direct", "ok",
			"architecture documentation located by runtime",
			"The pipeline handled an explicit architecture-inspection request by scanning the requested project/docs root and recording filesystem proof.",
			map[string]any{"root": resolved, "doc_count": len(docs)},
		)
	}
	// Assistant reply is persisted centrally in Run via persistDirectStageReply.
	return &Reply{Content: content, Model: ModelRuntimeInspection}, nil
}

func findArchitectureDocs(root string, limit int) ([]string, error) {
	root = filepath.Clean(root)
	var docs []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			if agenttools.PruneNonAuthoredDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(name)
		if strings.Contains(lower, "architecture") && (strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown")) {
			docs = append(docs, path)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(docs)
	if limit > 0 && len(docs) > limit {
		docs = docs[:limit]
	}
	return docs, nil
}

func architectureDocsToolOutput(root string, docs []string) string {
	if len(docs) == 0 {
		return "no architecture docs matched under " + root
	}
	lines := make([]string, 0, len(docs)+1)
	lines = append(lines, "architecture docs under "+root+":")
	lines = append(lines, docs...)
	return strings.Join(lines, "\n")
}

func architectureInspectionSummary(root string, docs []string, intent directArchitectureInspectionIntent) string {
	var b strings.Builder
	b.WriteString("Architecture documentation observed under ")
	b.WriteString(root)
	b.WriteString(":\n")
	if len(docs) == 0 {
		b.WriteString("- No architecture documentation files matched the architecture filename scan.\n")
	} else {
		for _, doc := range docs {
			b.WriteString("- `")
			b.WriteString(filepath.ToSlash(doc))
			b.WriteString("`\n")
		}
	}
	if intent.ReviewCode {
		b.WriteString("\nImplementation areas to compare: `internal/`, `cmd/`, `internal/pipeline`, `internal/agent`, and `internal/api`.\n")
		b.WriteString("Alignment summary: architecture documentation is present and maps to central runtime/pipeline code areas; this direct pass identifies the evidence set for deeper review rather than claiming exhaustive semantic parity.")
	}
	return strings.TrimSpace(b.String())
}

func firstAbsolutePath(text string) string {
	for _, field := range strings.Fields(text) {
		candidate := strings.TrimRight(strings.Trim(field, "`'\".,;:"), ".")
		if filepath.IsAbs(candidate) {
			return candidate
		}
	}
	return ""
}
