package directturn

import (
	"context"
	"fmt"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turntext"
	"roboticus/internal/session"
)

var directMarkdownCountInRE = regexp.MustCompile(`(?i)\bcount\s+markdown\s+files\s+recursively\s+in\s+(.+?)\s+and\s+return\s+only\s+the\s+number\b`)

type directMarkdownCountRequest struct {
	target    string
	countOnly bool
}

func parseDirectMarkdownCountRequest(prompt string, sess *session.Session, currentRoot string) (directMarkdownCountRequest, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if !strings.Contains(lower, "count markdown files recursively") {
		return directMarkdownCountRequest{}, false
	}
	countOnly := strings.Contains(lower, "return only the number")
	if !countOnly && !turntext.ContainsAnyMarker(lower, []string{"report the count", "report count", "tool-backed method", "method"}) {
		return directMarkdownCountRequest{}, false
	}
	makeRequest := func(target string) (directMarkdownCountRequest, bool) {
		if target == "" {
			return directMarkdownCountRequest{}, false
		}
		return directMarkdownCountRequest{target: target, countOnly: countOnly}, true
	}
	if strings.Contains(lower, "target docs dir") {
		if target := findSessionAliasPath(sess, "target docs dir means "); target != "" {
			return makeRequest(target)
		}
		if currentRoot != "" {
			return makeRequest(filepath.Join(currentRoot, "docs"))
		}
	}
	if countOnly {
		if match := directMarkdownCountInRE.FindStringSubmatch(prompt); len(match) == 2 {
			candidate := strings.Trim(strings.TrimSpace(match[1]), "`'\"")
			switch strings.ToLower(candidate) {
			case "workspace", "the workspace", "current workspace":
				return directMarkdownCountRequest{}, false
			}
			return makeRequest(candidate)
		}
	}
	if candidates := turntext.ExtractInspectionPathCandidates(prompt); len(candidates) == 1 {
		return makeRequest(candidates[0])
	}
	if match := directMarkdownCountInRE.FindStringSubmatch(prompt); len(match) == 2 {
		candidate := strings.Trim(strings.TrimSpace(match[1]), "`'\"")
		switch strings.ToLower(candidate) {
		case "workspace", "the workspace", "current workspace":
			return directMarkdownCountRequest{}, false
		}
		return makeRequest(candidate)
	}
	return directMarkdownCountRequest{}, false
}

func findSessionAliasPath(sess *session.Session, marker string) string {
	if sess == nil {
		return ""
	}
	marker = strings.ToLower(marker)
	for i := len(sess.Messages()) - 1; i >= 0; i-- {
		msg := sess.Messages()[i]
		if strings.ToLower(msg.Role) != "user" {
			continue
		}
		lower := strings.ToLower(msg.Content)
		idx := strings.Index(lower, marker)
		if idx < 0 {
			continue
		}
		after := msg.Content[idx+len(marker):]
		for _, candidate := range turntext.ExtractInspectionPathCandidates(after) {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" {
				return candidate
			}
		}
	}
	return ""
}

func (rt Runtime) StageFilesystemCountDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageFilesystemCountDirect)
	req, ok := parseDirectMarkdownCountRequest(t.Content, t.Session, rt.CurrentRoot)
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	target := req.target
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for filesystem count proof")
	}
	resolved, err := agenttools.ResolvePath(target, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err != nil {
		// Unresolvable/out-of-sandbox target: decline to the normal pipeline instead of 500-ing.
		return rt.declineDirectStageOnTargetError(ctx, t, "glob_files", MustJSON(map[string]string{"path": target, "pattern": "**/*.md"}), err.Error(), 0)
	}
	start := time.Now()
	count, err := countMarkdownFiles(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		// Missing/inaccessible root (WalkDir error): same decline contract.
		return rt.declineDirectStageOnTargetError(ctx, t, "glob_files", MustJSON(map[string]string{"path": target, "pattern": "**/*.md"}), err.Error(), duration)
	}
	output := "count=" + strconv.Itoa(count)
	if err := rt.recordDirectToolExecution(ctx, t, "glob_files", MustJSON(map[string]string{"path": target, "pattern": "**/*.md"}), output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("target", resolved)
	t.Trace.Annotate("markdown_count", count)
	t.Trace.EndSpan("ok")
	t.Session.SetInspectionTargetRoots([]string{resolved})
	t.Session.SetInspectionTargetSummary(turntext.InspectionShapingInspected(resolved))
	if t.Diag != nil {
		t.Diag.RecordEvent("filesystem_count_direct", "ok",
			"count-only filesystem request resolved by runtime",
			"The pipeline counted markdown files directly and returned only the required numeric output.",
			map[string]any{"target": resolved, "count": count},
		)
	}
	content := fmt.Sprintf("%d", count)
	if !req.countOnly {
		content = fmt.Sprintf("%d markdown files found under %s using recursive runtime filesystem enumeration with pattern **/*.md.", count, resolved)
	}
	return &Reply{Content: content, Model: ModelRuntimeFilesystem}, nil
}

func countMarkdownFiles(root string) (int, error) {
	count := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if agenttools.PruneNonAuthoredDir(d.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(d.Name())
		if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") {
			count++
		}
		return nil
	})
	return count, err
}
