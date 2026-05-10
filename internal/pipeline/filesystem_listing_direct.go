package pipeline

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

type directFilesystemListingIntent struct {
	Target string
	Kind   string
}

var directChildPathRE = regexp.MustCompile(`(?i)\bexplicit\s+child\s+path\s+(.+?)\s+under\b`)

func parseDirectFilesystemListingIntent(prompt string) (directFilesystemListingIntent, bool) {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	if strings.Contains(lower, "explicit child path") && strings.Contains(lower, "report two filenames") {
		if match := directChildPathRE.FindStringSubmatch(prompt); len(match) == 2 {
			candidate := strings.Trim(strings.TrimSpace(match[1]), "`'\"")
			if candidate != "" {
				return directFilesystemListingIntent{Target: candidate, Kind: "child_path"}, true
			}
		}
		for _, candidate := range extractInspectionPathCandidates(prompt) {
			candidate = strings.TrimSpace(candidate)
			if candidate != "" {
				return directFilesystemListingIntent{Target: candidate, Kind: "child_path"}, true
			}
		}
	}
	if strings.Contains(lower, "look in my downloads folder") || strings.Contains(lower, "look in downloads folder") {
		return directFilesystemListingIntent{Target: "~/Downloads", Kind: "downloads"}, true
	}
	return directFilesystemListingIntent{}, false
}

func (p *Pipeline) stageFilesystemListingDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("filesystem_listing_direct")
	intent, ok := parseDirectFilesystemListingIntent(pc.content)
	if !ok {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for filesystem listing proof")
	}
	resolved, err := agenttools.ResolvePath(intent.Target, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		output := "Error: " + err.Error()
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": intent.Target}), output, "error", 0)
		content := fmt.Sprintf("%s folder scan blocked by path policy; no files were listed because the target is outside the allowed sandbox.", displayListingTarget(intent))
		return p.finishDirectFilesystemListing(ctx, pc, intent, "", content, false)
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		output := "Error: " + err.Error()
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": intent.Target}), output, "error", duration)
		content := fmt.Sprintf("%s folder scan failed for `%s`: %s.", displayListingTarget(intent), intent.Target, err)
		return p.finishDirectFilesystemListing(ctx, pc, intent, resolved, content, false)
	}
	names := visibleEntryNames(entries, 12)
	output := strings.Join(names, "\n")
	if output == "" {
		output = "empty directory"
	}
	if err := p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": intent.Target}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	content := listingContent(intent, resolved, names)
	return p.finishDirectFilesystemListing(ctx, pc, intent, resolved, content, true)
}

func visibleEntryNames(entries []os.DirEntry, limit int) []string {
	var names []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		names = append(names, name)
	}
	sort.Strings(names)
	if limit > 0 && len(names) > limit {
		names = names[:limit]
	}
	return names
}

func listingContent(intent directFilesystemListingIntent, resolved string, names []string) string {
	if len(names) == 0 {
		return fmt.Sprintf("%s folder scan for `%s` observed no visible files.", displayListingTarget(intent), resolved)
	}
	switch intent.Kind {
	case "child_path":
		if len(names) == 1 {
			return fmt.Sprintf("Observed `%s` under `%s`.", names[0], resolved)
		}
		return fmt.Sprintf("Observed filenames under `%s`: `%s`, `%s`.", resolved, names[0], names[1])
	default:
		return fmt.Sprintf("%s folder scan for `%s` observed files/directories: `%s`.", displayListingTarget(intent), resolved, strings.Join(names, "`, `"))
	}
}

func displayListingTarget(intent directFilesystemListingIntent) string {
	if intent.Kind == "downloads" {
		return "Downloads"
	}
	return "Requested"
}

func (p *Pipeline) finishDirectFilesystemListing(ctx context.Context, pc *pipelineContext, intent directFilesystemListingIntent, resolved, content string, success bool) (*Outcome, error) {
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("target", intent.Target)
	pc.tr.Annotate("resolved", resolved)
	pc.tr.Annotate("listing_kind", intent.Kind)
	pc.tr.Annotate("success", success)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("filesystem_listing_direct", "ok",
			"filesystem listing request resolved by runtime",
			"The pipeline resolved an explicit listing request and either listed the allowed folder or reported the concrete sandbox blocker.",
			map[string]any{"target": intent.Target, "resolved": resolved, "kind": intent.Kind, "success": success},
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
		Model:     "runtime/filesystem",
	}), nil
}
