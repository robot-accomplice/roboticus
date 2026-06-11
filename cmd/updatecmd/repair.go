package updatecmd

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type RepairAction struct {
	Name             string `json:"name"`
	Status           string `json:"status"`
	Detail           string `json:"detail,omitempty"`
	SuggestedCommand string `json:"suggested_command,omitempty"`
}

type RepairSummary struct {
	Actions []RepairAction `json:"actions"`
}

func (s *RepairSummary) add(name, status, detail string) {
	s.Actions = append(s.Actions, RepairAction{Name: name, Status: status, Detail: detail})
}

func (s *RepairSummary) addWithCommand(name, status, detail, command string) {
	s.Actions = append(s.Actions, RepairAction{Name: name, Status: status, Detail: detail, SuggestedCommand: command})
}

// RunInstallCleanup runs safe, idempotent repair primitives shared by upgrade
// and mechanic. It intentionally avoids provider/skill downloads; those remain
// explicit update operations.
func RunInstallCleanup(ctx context.Context, configPath, currentVersion string) (RepairSummary, error) {
	_ = ctx // Reserved for future cleanup operations that need cancellation.
	var summary RepairSummary

	if _, repaired, err := reconcileUpdateState(configPath, currentVersion); err != nil {
		summary.add("updater_state", "failed", err.Error())
		return summary, err
	} else if repaired {
		summary.add("updater_state", "repaired", "reconciled update_state.json from local install artifacts")
	} else {
		summary.add("updater_state", "healthy", "already reconciled")
	}

	execPath, err := os.Executable()
	if err != nil {
		summary.add("stale_sidecars", "needs_manual_action", "unable to determine executable path: "+err.Error())
		return summary, nil
	}
	if resolved, err := filepath.EvalSymlinks(execPath); err == nil {
		execPath = resolved
	}
	cleanupStaleSidecars(execPath, &summary)
	return summary, nil
}

func cleanupStaleSidecars(execPath string, summary *RepairSummary) {
	pattern := execPath + ".old*"
	matches, err := filepath.Glob(pattern)
	if err != nil {
		summary.add("stale_sidecars", "failed", err.Error())
		return
	}
	if len(matches) == 0 {
		summary.add("stale_sidecars", "healthy", "no stale updater sidecars found")
		return
	}

	removed := 0
	var blocked []string
	for _, path := range matches {
		if !isSidecarForExecutable(execPath, path) {
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			blocked = append(blocked, path+" (stat failed: "+err.Error()+")")
			continue
		}
		if info.IsDir() {
			blocked = append(blocked, path+" (directory)")
			continue
		}
		// A just-replaced running binary can remain locked on Windows. Try
		// removal anyway; a sharing violation becomes manual-action evidence.
		if err := os.Remove(path); err != nil {
			blocked = append(blocked, path+" (remove failed: "+err.Error()+")")
			continue
		}
		removed++
	}

	switch {
	case removed > 0 && len(blocked) == 0:
		summary.add("stale_sidecars", "repaired", "removed stale updater sidecars")
	case removed > 0:
		summary.addWithCommand(
			"stale_sidecars",
			"needs_manual_action",
			"removed some sidecars; blocked sidecars may be held by a running Roboticus daemon or another process. Stop Roboticus and rerun `roboticus upgrade all`; if still blocked, use the fallback command. Blocked sidecars: "+strings.Join(blocked, "; "),
			staleSidecarCleanupCommand(blocked),
		)
	case len(blocked) > 0:
		summary.addWithCommand(
			"stale_sidecars",
			"needs_manual_action",
			"blocked sidecars may be held by a running Roboticus daemon or another process. Stop Roboticus and rerun `roboticus upgrade all`; if still blocked, use the fallback command. Blocked sidecars: "+strings.Join(blocked, "; "),
			staleSidecarCleanupCommand(blocked),
		)
	default:
		summary.add("stale_sidecars", "healthy", "no stale updater sidecars found")
	}
}

func staleSidecarCleanupCommand(blocked []string) string {
	paths := make([]string, 0, len(blocked))
	for _, entry := range blocked {
		path := entry
		if idx := strings.Index(path, " ("); idx >= 0 {
			path = path[:idx]
		}
		path = strings.TrimSpace(path)
		if path != "" {
			paths = append(paths, path)
		}
	}
	if len(paths) == 0 {
		return "Stop any running Roboticus process, then remove the stale .old* sidecar files manually."
	}
	if runtime.GOOS == "windows" {
		quoted := make([]string, 0, len(paths))
		for _, path := range paths {
			quoted = append(quoted, "'"+strings.ReplaceAll(path, "'", "''")+"'")
		}
		return "Stop Roboticus, then run in an elevated PowerShell: Remove-Item -LiteralPath " + strings.Join(quoted, ", ") + " -Force"
	}
	quoted := make([]string, 0, len(paths))
	for _, path := range paths {
		quoted = append(quoted, strconv.Quote(path))
	}
	return "Stop Roboticus, then run: rm -f -- " + strings.Join(quoted, " ")
}

func isSidecarForExecutable(execPath, sidecar string) bool {
	base := execPath + ".old"
	return sidecar == base || strings.HasPrefix(sidecar, base+"-")
}
