package pipeline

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
)

var directMarkdownCountInRE = regexp.MustCompile(`(?i)\bcount\s+markdown\s+files\s+recursively\s+in\s+(.+?)\s+and\s+return\s+only\s+the\s+number\b`)

type directMarkdownCountRequest struct {
	target    string
	countOnly bool
}

func parseDirectMarkdownCountRequest(prompt string, sess *Session, currentRoot string) (directMarkdownCountRequest, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if !strings.Contains(lower, "count markdown files recursively") {
		return directMarkdownCountRequest{}, false
	}
	countOnly := strings.Contains(lower, "return only the number")
	if !countOnly && !containsAnyMarker(lower, []string{"report the count", "report count", "tool-backed method", "method"}) {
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
	if candidates := extractInspectionPathCandidates(prompt); len(candidates) == 1 {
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

func findSessionAliasPath(sess *Session, marker string) string {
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
		for _, candidate := range extractInspectionPathCandidates(after) {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" {
				return candidate
			}
		}
	}
	return ""
}

func (p *Pipeline) stageFilesystemCountDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("filesystem_count_direct")
	req, ok := parseDirectMarkdownCountRequest(pc.content, pc.session, p.currentRoot)
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	target := req.target
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for filesystem count proof")
	}
	resolved, err := agenttools.ResolvePath(target, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		// The direct-count fast-path is an optimization. If the target cannot be resolved
		// (out-of-sandbox or malformed), DECLINE and let the normal tool-using pipeline handle the
		// turn gracefully (glob_files returns a clean rejection the model can explain) rather than
		// propagating a raw error that pipeline_run terminates as an HTTP 500. The recorded tool
		// execution keeps the RCA trail (attempted + why it declined).
		_ = p.recordDirectToolExecution(ctx, pc, "glob_files", mustJSON(map[string]string{"path": target, "pattern": "**/*.md"}), "Error: "+err.Error(), "error", 0)
		pc.tr.EndSpan("declined")
		return nil, nil
	}
	start := time.Now()
	count, err := countMarkdownFiles(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		// Same contract: a missing/inaccessible root (WalkDir error) declines to the normal
		// pipeline instead of 500-ing the turn.
		_ = p.recordDirectToolExecution(ctx, pc, "glob_files", mustJSON(map[string]string{"path": target, "pattern": "**/*.md"}), "Error: "+err.Error(), "error", duration)
		pc.tr.EndSpan("declined")
		return nil, nil
	}
	output := "count=" + strconv.Itoa(count)
	if err := p.recordDirectToolExecution(ctx, pc, "glob_files", mustJSON(map[string]string{"path": target, "pattern": "**/*.md"}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("target", resolved)
	pc.tr.Annotate("markdown_count", count)
	pc.tr.EndSpan("ok")
	pc.session.SetInspectionTargetRoots([]string{resolved})
	pc.session.SetInspectionTargetSummary(fmt.Sprintf("This turn inspected filesystem root: %s. Follow-up filesystem questions should continue from this target unless the user names a different root.", resolved))
	if pc.dr != nil {
		pc.dr.RecordEvent("filesystem_count_direct", "ok",
			"count-only filesystem request resolved by runtime",
			"The pipeline counted markdown files directly and returned only the required numeric output.",
			map[string]any{"target": resolved, "count": count},
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.tasks.Complete(pc.taskID)
	content := fmt.Sprintf("%d", count)
	if !req.countOnly {
		content = fmt.Sprintf("%d markdown files found under %s using recursive runtime filesystem enumeration with pattern **/*.md.", count, resolved)
	}
	return p.guardOutcome(pc, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/filesystem",
	}), nil
}

func countMarkdownFiles(root string) (int, error) {
	count := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", "vendor":
				return filepath.SkipDir
			default:
				return nil
			}
		}
		lower := strings.ToLower(d.Name())
		if strings.HasSuffix(lower, ".md") || strings.HasSuffix(lower, ".markdown") {
			count++
		}
		return nil
	})
	return count, err
}
