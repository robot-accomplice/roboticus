package directturn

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
	"roboticus/internal/pipeline/trace"
	"roboticus/internal/pipeline/turntext"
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
		for _, candidate := range turntext.ExtractInspectionPathCandidates(prompt) {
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

func (rt Runtime) StageFilesystemListingDirect(ctx context.Context, t Turn) (*Reply, error) {
	t.Trace.BeginStage(trace.StageFilesystemListingDirect)
	intent, ok := parseDirectFilesystemListingIntent(t.Content)
	if !ok {
		t.Trace.EndSpan("skipped")
		return nil, nil
	}
	if rt.Store == nil {
		t.Trace.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for filesystem listing proof")
	}
	resolved, err := agenttools.ResolvePath(intent.Target, t.Session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: t.Session.AllowedPaths})
	if err != nil {
		output := "Error: " + err.Error()
		_ = rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": intent.Target}), output, "error", 0)
		content := fmt.Sprintf("%s folder scan blocked by path policy; no files were listed because the target is outside the allowed sandbox.", displayListingTarget(intent))
		return rt.finishDirectFilesystemListing(ctx, t, intent, "", content, false)
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		output := "Error: " + err.Error()
		_ = rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": intent.Target}), output, "error", duration)
		content := fmt.Sprintf("%s folder scan failed for `%s`: %s.", displayListingTarget(intent), intent.Target, err)
		return rt.finishDirectFilesystemListing(ctx, t, intent, resolved, content, false)
	}
	names := visibleEntryNames(entries, 12)
	output := strings.Join(names, "\n")
	if output == "" {
		output = "empty directory"
	}
	if err := rt.recordDirectToolExecution(ctx, t, "list_directory", MustJSON(map[string]string{"path": intent.Target}), output, "success", duration); err != nil {
		t.Trace.EndSpan("error")
		return nil, err
	}
	content := listingContent(intent, resolved, names)
	return rt.finishDirectFilesystemListing(ctx, t, intent, resolved, content, true)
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

func (rt Runtime) finishDirectFilesystemListing(ctx context.Context, t Turn, intent directFilesystemListingIntent, resolved, content string, success bool) (*Reply, error) {
	t.Trace.Annotate("matched", true)
	t.Trace.Annotate("target", intent.Target)
	t.Trace.Annotate("resolved", resolved)
	t.Trace.Annotate("listing_kind", intent.Kind)
	t.Trace.Annotate("success", success)
	t.Trace.EndSpan("ok")
	if t.Diag != nil {
		t.Diag.RecordEvent("filesystem_listing_direct", "ok",
			"filesystem listing request resolved by runtime",
			"The pipeline resolved an explicit listing request and either listed the allowed folder or reported the concrete sandbox blocker.",
			map[string]any{"target": intent.Target, "resolved": resolved, "kind": intent.Kind, "success": success},
		)
	}
	return &Reply{Content: content, Model: ModelRuntimeFilesystem}, nil
}
