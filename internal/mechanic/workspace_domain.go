// workspace_domain.go — Mechanic WORKSPACE domain (v1.3.0).
//
// workspaceDomain is the TierProposeOnly repair domain that tidies the agent's
// working directory. It is SAFETY-FIRST and CONSERVATIVE because it MOVES the
// operator's files: it flags ONLY unambiguous mechanical detritus by SIGNATURE
// (never by name/age/size alone — the basalt-orchid over-match lesson), it is
// propose-only (apply=false proposes and mutates nothing), and apply=true MOVES
// each flagged file into a workspace quarantine dir (reversible) rather than
// deleting. A false positive is therefore impossible to auto-destroy.
//
// Scan scope is the workspace ROOT only, non-recursive: subdirectories are real
// working areas (user content) and are left entirely alone, as are dotdirs
// (.git, …) and the quarantine dir itself. Containment is enforced via
// core.IsPathAllowed so the domain can never act outside the workspace root.
//
// EXPLICITLY OUT OF SCOPE (deterministic v1): "abandoned test fixtures" and
// "orphaned vault notes". Both need judgment, not a deterministic signature —
// fixtures look like real content, and orphaned-vault detection is exactly the
// basalt-orchid name-match trap. They are the bounded propose-only
// grounding-judge follow-up (see groundingJudgeWorkspaceSeam below); this domain
// deliberately does not implement them.

package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/core"
)

const (
	// workspaceQuarantineSubdir is the directory (under the workspace root) where
	// flagged detritus is MOVED on apply. It mirrors the DB-hygiene precedent
	// (internal/db/hygiene_recovery_artifacts.go) of a "mechanic-quarantine"
	// sibling so removal is reversible. It is itself skipped by the scan.
	workspaceQuarantineSubdir = "mechanic-quarantine"
)

// detritusExactNames are OS/editor artifacts matched by EXACT base name. These
// files are mechanically generated and never carry operator intent.
var detritusExactNames = map[string]struct{}{
	".DS_Store": {}, // macOS Finder metadata
	"Thumbs.db": {}, // Windows Explorer thumbnail cache
}

// detritusSuffixes are OS/editor artifacts matched by WHOLE suffix. Each suffix
// is checked against the full base name so "archive.tmpx" (not .tmp) and
// "important.tmp.md" (ends in .md) are NOT matched — only a file whose name
// genuinely ends in one of these signatures is flagged.
//
// Deliberately EXCLUDED for safety: any "scratch prefix" convention. A grep of
// the codebase found no proven scratch/tmp naming convention for workspace
// writes, so flagging by prefix would be guessing — omitted per the conservative
// rule (flag only what we can prove is detritus).
var detritusSuffixes = []string{
	"~",     // editor backup (foo~)
	".swp",  // vim swap
	".swo",  // vim swap (secondary)
	".tmp",  // generic temporary
	".temp", // generic temporary
}

// groundingJudgeWorkspaceSeam documents the deferred classes. It is a no-op
// marker the follow-up will replace with a bounded propose-only grounding-judge
// escalation; keeping the seam named here (rather than a TODO) records WHY the
// work is deferred: these classes require judgment, not a deterministic
// signature, and orphaned-vault detection risks the basalt-orchid over-match.
const groundingJudgeWorkspaceSeam = "abandoned-test-fixtures and orphaned-vault notes are deferred to the grounding-judge follow-up"

// workspaceDomain tidies the agent workspace root. root is the expanded agent
// workspace directory (c.Agent.Workspace), already tilde-expanded by the config
// layer.
type workspaceDomain struct {
	root string
}

func (d workspaceDomain) Name() string   { return DomainWorkspace }
func (d workspaceDomain) Tier() RiskTier { return TierProposeOnly }

// Repair scans the workspace root for detritus. apply=false populates Proposed
// only (no mutation); apply=true MOVES each flagged file to the quarantine dir
// and records Applied actions. It is idempotent: once detritus is moved, a
// re-run finds nothing.
func (d workspaceDomain) Repair(_ context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	candidates, err := d.scan()
	if err != nil {
		report.Err = err
		return report, err
	}

	if !apply {
		report.Proposed = d.proposeActions(candidates)
		report.Detail = WorkspaceScanResult{Root: d.root, Detritus: candidates}
		return report, nil
	}

	applied, moved, err := d.quarantine(candidates)
	if err != nil {
		report.Applied = applied
		report.Err = err
		return report, err
	}
	report.Applied = applied
	report.Detail = WorkspaceScanResult{Root: d.root, Detritus: moved}
	return report, nil
}

// WorkspaceScanResult is the typed Detail of a workspace pass: the scanned root
// and the relpaths of the detritus proposed (propose mode) or moved (apply).
type WorkspaceScanResult struct {
	Root     string   `json:"root"`
	Detritus []string `json:"detritus,omitempty"`
}

// scan returns the base names of detritus directly under the workspace root.
// It is non-recursive: directories (real working areas, dotdirs, the quarantine
// dir) are skipped. Every returned name is re-verified to be contained in the
// root via core.IsPathAllowed so the domain can never escape the workspace.
func (d workspaceDomain) scan() ([]string, error) {
	root := strings.TrimSpace(d.root)
	if root == "" {
		return nil, fmt.Errorf("workspace domain: empty workspace root")
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, fmt.Errorf("workspace domain: read root %q: %w", root, err)
	}
	var out []string
	for _, entry := range entries {
		// Non-recursive: never descend into subdirectories. This also skips the
		// quarantine dir and dotdirs like .git in one rule.
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if !isDetritus(name) {
			continue
		}
		// Containment belt-and-suspenders: the path must resolve inside the root.
		full := filepath.Join(root, name)
		if !core.IsPathAllowed(full, root, nil) {
			continue
		}
		out = append(out, name)
	}
	return out, nil
}

// isDetritus reports whether a base name matches an unambiguous OS/editor cruft
// signature: an exact known name, or a whole-suffix match. It never considers
// age, size, or unknown-ness — only the signature.
func isDetritus(name string) bool {
	if _, ok := detritusExactNames[name]; ok {
		return true
	}
	for _, suffix := range detritusSuffixes {
		// A bare suffix must not match a file that IS the suffix (e.g. a file
		// literally named "~"): require at least one character before it.
		if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// proposeActions renders each detritus candidate as a propose Action: the
// relpath plus why, and the reversal that would apply (move to quarantine).
func (d workspaceDomain) proposeActions(names []string) []Action {
	out := make([]Action, 0, len(names))
	for _, name := range names {
		out = append(out, Action{
			Summary:  fmt.Sprintf("%s: unambiguous workspace detritus (%s)", name, detritusReason(name)),
			Reversal: "decline the proposal; nothing is moved until confirmed",
		})
	}
	return out
}

// quarantine MOVES each candidate into the quarantine dir and returns the
// applied actions plus the names actually moved. It NEVER deletes. A move that
// fails surfaces the error (fail-loud) with whatever was already applied.
func (d workspaceDomain) quarantine(names []string) ([]Action, []string, error) {
	if len(names) == 0 {
		return nil, nil, nil
	}
	quarantineDir := filepath.Join(d.root, workspaceQuarantineSubdir)
	if err := os.MkdirAll(quarantineDir, 0o700); err != nil {
		return nil, nil, fmt.Errorf("workspace domain: create quarantine %q: %w", quarantineDir, err)
	}

	var applied []Action
	var moved []string
	for _, name := range names {
		src := filepath.Join(d.root, name)
		dst := filepath.Join(quarantineDir, name)
		// Containment: both ends must stay inside the workspace root.
		if !core.IsPathAllowed(src, d.root, nil) || !core.IsPathAllowed(dst, d.root, nil) {
			continue
		}
		if err := os.Rename(src, dst); err != nil {
			return applied, moved, fmt.Errorf("workspace domain: quarantine %q: %w", name, err)
		}
		applied = append(applied, Action{
			Summary:  fmt.Sprintf("%s: moved to quarantine (%s)", name, detritusReason(name)),
			Reversal: "restore from " + dst,
		})
		moved = append(moved, name)
	}
	return applied, moved, nil
}

// detritusReason describes the matched signature for the Action summary.
func detritusReason(name string) string {
	if _, ok := detritusExactNames[name]; ok {
		return "OS/editor cruft: " + name
	}
	for _, suffix := range detritusSuffixes {
		if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
			return "editor/temp suffix " + suffix
		}
	}
	return "detritus"
}
