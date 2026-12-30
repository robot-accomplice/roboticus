package tools

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// ToolSandboxSnapshot captures the sandbox constraints at the time a tool
// is invoked. Tools should consult this to enforce confinement.
type ToolSandboxSnapshot struct {
	AllowedPaths      []string
	MaxFileBytes      int64
	ReadOnly          bool
	ScriptConfinement bool
}

// ErrSandboxDenied marks an error as CONFINEMENT REFUSING A PATH, as opposed to the sandbox
// being misconfigured or a filesystem call failing.
//
// It exists so the refusal is identifiable without reading its message. Every refusal below was
// an untyped fmt.Errorf, so it reached the tool ledger as status="error" -- the same bucket as a
// tool that genuinely broke -- and callers who needed the distinction reconstructed it by
// substring-matching the prose. That is fragile against any rewording, and it is the same
// anti-pattern typed exec.ExitError inspection replaced on the exec-kill path.
//
// The distinction is load-bearing beyond tidiness: a refusal is the FRAMEWORK declining, while a
// tool failing on the model's own arguments is the MODEL's doing. A benchmark that cannot tell
// them apart scores the framework's refusal as the model's quality.
//
// Wrap with %w; never return it bare, so the specific reason survives for a human reader.
var ErrSandboxDenied = errors.New("sandbox denied")

// Sandbox limits.
const (
	MaxFileBytes     = 1 << 20 // 1 MiB
	MaxSearchResults = 100
	MaxWalkFiles     = 5000
)

// ResolvePath resolves a tool path against the workspace and optional allowed
// paths. Relative paths are anchored to the workspace. Absolute paths are only
// allowed when they fall under an explicitly allowed path. Home shortcuts are
// rejected to avoid shell/user-environment dependent expansion.
func ResolvePath(path, workspace string, snapshot *ToolSandboxSnapshot) (string, error) {
	if strings.HasPrefix(path, "~") {
		return "", fmt.Errorf("%w: home-directory shortcuts are not allowed; use a workspace-relative path or an explicitly allowed absolute path", ErrSandboxDenied)
	}

	if filepath.IsAbs(path) {
		cleanPath := canonicalSandboxPath(path)
		ok, err := canonicalPathConfined(cleanPath, workspace, snapshot)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", fmt.Errorf("%w: absolute paths must be in allowed_paths list; do not retry this path with other filesystem or MCP tools", ErrSandboxDenied)
		}
		return cleanPath, nil
	}

	// A relative path passes the lexical workspace check first, then the same canonical check as
	// an absolute path: a symlink inside the workspace that points outside it (./escape -> /etc)
	// is clean lexically and escapes only when resolved. The lexical path is returned, so callers
	// keep the workspace-anchored form they display and compare.
	abs, err := NormalizeWorkspaceRelPath(path, workspace)
	if err != nil {
		return "", err
	}
	ok, err := canonicalPathConfined(canonicalSandboxPath(abs), workspace, snapshot)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", fmt.Errorf("%w: path %q resolves through a symlink outside workspace %q", ErrSandboxDenied, path, workspace)
	}
	return abs, nil
}

// canonicalPathConfined reports whether a canonical (symlink-resolved) path is inside the
// canonical workspace or one of the snapshot's allowed paths.
func canonicalPathConfined(cleanPath, workspace string, snapshot *ToolSandboxSnapshot) (bool, error) {
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return false, fmt.Errorf("invalid workspace: %w", err)
	}
	if pathWithinSandboxRoot(cleanPath, canonicalSandboxPath(absWorkspace)) {
		return true, nil
	}
	if snapshot != nil {
		for _, allowed := range snapshot.AllowedPaths {
			if pathWithinSandboxRoot(cleanPath, canonicalSandboxPath(allowed)) {
				return true, nil
			}
		}
	}
	return false, nil
}

// ValidatePath checks that the given path is within the workspace and within
// any allowed paths defined by the sandbox snapshot. Returns an error if the
// path escapes confinement.
func ValidatePath(path, workspace string, snapshot *ToolSandboxSnapshot) error {
	if workspace == "" {
		return fmt.Errorf("workspace must not be empty")
	}

	cleaned, err := ResolvePath(path, workspace, snapshot)
	if err != nil {
		return err
	}

	// Absolute paths are already validated against the allowlist in ResolvePath.
	if filepath.IsAbs(path) {
		return nil
	}

	// Relative paths must stay within workspace.
	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return fmt.Errorf("invalid workspace: %w", err)
	}

	if !strings.HasPrefix(cleaned, absWorkspace+string(filepath.Separator)) && cleaned != absWorkspace {
		return fmt.Errorf("%w: path %q escapes workspace %q", ErrSandboxDenied, path, workspace)
	}

	if snapshot != nil && len(snapshot.AllowedPaths) > 0 {
		allowed := false
		for _, ap := range snapshot.AllowedPaths {
			absAP, err := filepath.Abs(ap)
			if err != nil {
				continue
			}
			absAP = canonicalSandboxPath(absAP)
			if pathWithinSandboxRoot(cleaned, absAP) {
				allowed = true
				break
			}
		}
		if !allowed {
			return fmt.Errorf("%w: path %q not in allowed paths", ErrSandboxDenied, path)
		}
	}

	return nil
}

// NormalizeWorkspaceRelPath resolves a path (absolute or relative) to an
// absolute clean path anchored within the workspace. Returns an error if the
// result would escape the workspace (e.g. via "../").
func NormalizeWorkspaceRelPath(path, workspace string) (string, error) {
	if workspace == "" {
		return "", fmt.Errorf("workspace must not be empty")
	}

	absWorkspace, err := filepath.Abs(workspace)
	if err != nil {
		return "", fmt.Errorf("invalid workspace: %w", err)
	}

	var abs string
	if filepath.IsAbs(path) {
		abs = filepath.Clean(path)
	} else {
		abs = filepath.Clean(filepath.Join(absWorkspace, path))
	}

	// Verify the resolved path doesn't escape the workspace.
	if !strings.HasPrefix(abs, absWorkspace+string(filepath.Separator)) && abs != absWorkspace {
		return "", fmt.Errorf("%w: path %q resolves outside workspace %q", ErrSandboxDenied, path, workspace)
	}

	return abs, nil
}

func canonicalSandboxPath(path string) string {
	cleaned := filepath.Clean(path)
	if abs, err := filepath.Abs(cleaned); err == nil {
		cleaned = abs
	}
	cleaned = canonicalizeSandboxAncestor(cleaned)
	return filepath.Clean(cleaned)
}

func canonicalizeSandboxAncestor(path string) string {
	cleaned := filepath.Clean(path)
	current := cleaned
	var suffix []string
	for {
		if resolved, err := filepath.EvalSymlinks(current); err == nil {
			canonical := filepath.Clean(resolved)
			for i := len(suffix) - 1; i >= 0; i-- {
				canonical = filepath.Join(canonical, suffix[i])
			}
			return canonical
		} else if !os.IsNotExist(err) {
			return cleaned
		}
		parent := filepath.Dir(current)
		if parent == current {
			return cleaned
		}
		suffix = append(suffix, filepath.Base(current))
		current = parent
	}
}

func pathWithinSandboxRoot(path, root string) bool {
	path = canonicalSandboxPath(path)
	root = canonicalSandboxPath(root)
	if sameSandboxPath(path, root) {
		return true
	}
	sepRoot := root + string(filepath.Separator)
	if sandboxPathCaseInsensitive() {
		return strings.HasPrefix(strings.ToLower(path), strings.ToLower(sepRoot))
	}
	return strings.HasPrefix(path, sepRoot)
}

func sameSandboxPath(a, b string) bool {
	if sandboxPathCaseInsensitive() {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func sandboxPathCaseInsensitive() bool {
	switch runtime.GOOS {
	case "darwin", "windows":
		return true
	default:
		return false
	}
}
