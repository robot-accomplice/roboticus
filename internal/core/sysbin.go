package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// knownSystemBinaryPaths lists trusted absolute locations for fixed OS/system
// utilities so Roboticus does not rely on mutable PATH entries before standard
// system directories (KOP-166, Sonar go:S4036).
var knownSystemBinaryPaths = map[string][]string{
	"open":            {"/usr/bin/open"},
	"xdg-open":        {"/usr/bin/xdg-open", "/usr/local/bin/xdg-open"},
	"git":             {"/usr/bin/git", "/opt/homebrew/bin/git", "/usr/local/bin/git"},
	"uvx":             {"/opt/homebrew/bin/uvx", "/usr/local/bin/uvx", "/usr/bin/uvx"},
	"codesign":        {"/usr/bin/codesign"},
	"restorecon":      {"/sbin/restorecon", "/usr/sbin/restorecon"},
	"launchctl":       {"/bin/launchctl"},
	"sysctl":          {"/usr/sbin/sysctl", "/sbin/sysctl", "/usr/bin/sysctl"},
	"nvidia-smi":      {"/usr/bin/nvidia-smi", "/usr/local/bin/nvidia-smi"},
	"system_profiler": {"/usr/sbin/system_profiler"},
}

// ResolveSystemBinary resolves a fixed system binary name by checking known
// standard absolute locations first, then falling back to exec.LookPath, and
// finally returning name unchanged so exec.Command produces its standard error.
func ResolveSystemBinary(name string) string {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || filepath.IsAbs(trimmed) {
		return trimmed
	}
	if strings.EqualFold(trimmed, "cmd") || strings.EqualFold(trimmed, "cmd.exe") {
		if root := strings.TrimSpace(os.Getenv("SystemRoot")); root != "" {
			cand := filepath.Join(root, "System32", "cmd.exe")
			if isExecutableFile(cand) {
				return cand
			}
		}
		if isExecutableFile(`C:\Windows\System32\cmd.exe`) {
			return `C:\Windows\System32\cmd.exe`
		}
	}
	for _, cand := range knownSystemBinaryPaths[trimmed] {
		if isExecutableFile(cand) {
			return cand
		}
	}
	if resolved, err := exec.LookPath(trimmed); err == nil && resolved != "" {
		return resolved
	}
	return trimmed
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
