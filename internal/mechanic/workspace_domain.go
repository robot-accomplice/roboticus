// workspace_domain.go — Mechanic WORKSPACE domain (v1.3.0).
//
// workspaceDomain is the TierProposeOnly repair domain that tidies the agent's
// working directory. It is SAFETY-FIRST and CONSERVATIVE because it MOVES the
// operator's files: it flags ONLY unambiguous mechanical detritus by SIGNATURE
// (never by name/age/size alone — a name-matching cleanup once swept up an operator's own
// file, so a name is never sufficient evidence), it is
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
// fixtures look like real content, and orphaned-vault detection is exactly the kind of
// name-matching that has produced false positives before. They are the bounded propose-only
// follow-up handled by mechanicWorkspaceJudge (daemon/mechanic_workspace_judge.go); this domain
// deliberately does not implement them.

package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/core"
)

const (
	// workspaceQuarantineSubdir is the directory (under the workspace root) where
	// flagged detritus is MOVED on apply. It mirrors the DB-hygiene precedent
	// (internal/db/hygiene_recovery_artifacts.go) of a "mechanic-quarantine"
	// sibling so removal is reversible. It is itself skipped by the scan.
	workspaceQuarantineSubdir = "mechanic-quarantine"

	// workspaceQuarantineKey is the SINGLE Selection key shared by every workspace
	// proposal (structural detritus and judge-confirmed ambiguous files alike). The
	// workspace domain accepts or declines its quarantine sweep as a whole through
	// the per-item confirm surface; every move is reversible (quarantined, never
	// deleted).
	workspaceQuarantineKey = "workspace:quarantine"

	// defaultWorkspaceJudgeMaxCandidates bounds how many ambiguous candidates
	// (stale unlinked vault notes, test fixtures) a single workspace pass sends to
	// the LLM judge. Large vaults can hold hundreds of stale unlinked notes; an
	// unbounded loop starves a single-slot local model and blows the domain deadline.
	defaultWorkspaceJudgeMaxCandidates = 10

	// defaultWorkspaceJudgePassBudget caps total wall-clock time spent in the LLM
	// judge loop per workspace pass so `roboticus mechanic check` always completes
	// promptly even on a busy local inference server.
	defaultWorkspaceJudgePassBudget = 30 * time.Second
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
// Deliberately EXCLUDED for safety: any "scratch PREFIX" convention. A grep of
// the codebase found no proven scratch/tmp naming convention for workspace
// writes, so flagging by prefix would be guessing — omitted per the conservative
// rule (flag only what we can prove is detritus). The explicit, opt-in scratch
// SUFFIX convention below is the sanctioned exception: a file is disposable only
// if its author named it so.
var detritusSuffixes = []string{
	"~",     // editor backup (foo~)
	".swp",  // vim swap
	".swo",  // vim swap (secondary)
	".tmp",  // generic temporary
	".temp", // generic temporary
}

// scratchSuffixes are the EXPLICIT disposable-scratch naming convention: a file
// whose base name ends in one of these opts in to being reclaimed by the mechanic.
// Because the signal is an author-declared suffix (not age, size, or a guessed
// prefix), an ordinary `.md`/`.txt` working file is never matched — only a file
// deliberately named `<name>.scratch.md` / `<name>.scratch.txt`. This is the
// deterministic sweep for agent-written scratch / cost-report artifacts; see
// docs/configuration.md (the `[mechanic]` scratch convention).
var scratchSuffixes = []string{
	".scratch.md",
	".scratch.txt",
}

// workspaceDomain tidies the agent workspace root. root is the expanded agent
// workspace directory (c.Agent.Workspace), already tilde-expanded by the config
// layer.
//
// The AMBIGUOUS classes (abandoned test fixtures, orphaned vault notes) are
// handled by an optional bounded grounding judge: see workspace_judge.go. When
// judge is nil the domain is mechanical-only (graceful degradation). vaultRoot is
// the Obsidian vault path used only for orphaned-note candidacy; empty disables
// that class.
type workspaceDomain struct {
	root               string
	vaultRoot          string
	judge              WorkspaceJudge
	maxJudgeCandidates int
	judgePassBudget    time.Duration
}

func (d workspaceDomain) Name() string   { return DomainWorkspace }
func (d workspaceDomain) Tier() RiskTier { return TierProposeOnly }

// Repair scans the workspace root for detritus. apply=false populates Proposed
// only (no mutation); apply=true MOVES each flagged file to the quarantine dir
// and records Applied actions. It is idempotent: once detritus is moved, a
// re-run finds nothing.
func (d workspaceDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}

	candidates, err := d.scan()
	if err != nil {
		report.Err = err
		return report, err
	}

	// Ambiguous classes (test fixtures, orphaned vault notes): classify the
	// structurally-flagged candidates with the bounded grounding judge. Returns
	// nothing when no judge is wired (graceful degradation) or nothing qualifies.
	judgeConfirmed := d.judgeDetritus(ctx)

	if !apply {
		report.Proposed = d.proposeActions(candidates)
		report.Proposed = append(report.Proposed, d.proposeJudgeActions(judgeConfirmed)...)
		report.Detail = WorkspaceScanResult{Root: d.root, Detritus: candidates}
		return report, nil
	}

	applied, moved, err := d.quarantine(candidates)
	if err != nil {
		report.Applied = applied
		report.Err = err
		return report, err
	}
	// Judge-confirmed ambiguous files follow the SAME apply path: move to
	// quarantine (reversible, never deleted) only because the operator confirmed.
	judgeApplied, err := d.quarantineJudge(judgeConfirmed)
	report.Applied = append(applied, judgeApplied...)
	if err != nil {
		report.Err = err
		return report, err
	}
	report.Detail = WorkspaceScanResult{Root: d.root, Detritus: moved}
	return report, nil
}

// judgeDetritus runs each structurally-gathered ambiguous candidate past the
// bounded judge and returns only those the judge classified as detritus with
// high confidence. A nil judge yields nil. Working-file, low-confidence, and
// error verdicts are dropped (fail-safe: keep the operator's file).
func (d workspaceDomain) judgeDetritus(ctx context.Context) []ambiguousCandidate {
	cands := d.gatherAmbiguousCandidates()
	if len(cands) == 0 {
		return nil
	}
	maxCands := d.maxJudgeCandidates
	if maxCands <= 0 {
		maxCands = defaultWorkspaceJudgeMaxCandidates
	}
	if len(cands) > maxCands {
		cands = cands[:maxCands]
	}
	budget := d.judgePassBudget
	if budget <= 0 {
		budget = defaultWorkspaceJudgePassBudget
	}
	passCtx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	var confirmed []ambiguousCandidate
	for _, c := range cands {
		if passCtx.Err() != nil {
			break
		}
		verdict, err := d.judge.ClassifyFile(passCtx, c.evidence)
		if err != nil {
			// Fail-safe: a judge error never proposes the file. It also ends the pass: the next
			// file goes to the same route, which just failed. Recorded 2026-12-05: a local route
			// slower than the 6s judge deadline took one timed-out call per candidate, back to
			// back, for the whole workspace. The rest wait for the next heartbeat.
			break
		}
		if verdict.proposeDetritus() {
			confirmed = append(confirmed, c)
		}
	}
	return confirmed
}

// proposeJudgeActions renders each judge-confirmed candidate as a propose Action,
// clearly marked as a grounding-judge classification.
func (d workspaceDomain) proposeJudgeActions(cands []ambiguousCandidate) []Action {
	out := make([]Action, 0, len(cands))
	for _, c := range cands {
		out = append(out, Action{
			Key:      workspaceQuarantineKey,
			Summary:  fmt.Sprintf("%s: %s %s: %s", c.evidence.RelPath, judgeProposalMarker, "ambiguous file classified as detritus", c.evidence.WhyFlagged),
			Reversal: "decline the proposal; nothing is moved until confirmed",
		})
	}
	return out
}

// quarantineJudge MOVES each judge-confirmed candidate into the WORKSPACE
// quarantine dir (reversible; never deleted). A vault candidate is moved out of
// the vault into the workspace quarantine so the move is contained and auditable.
// Fail-loud: a move error surfaces with whatever was already applied.
func (d workspaceDomain) quarantineJudge(cands []ambiguousCandidate) ([]Action, error) {
	if len(cands) == 0 {
		return nil, nil
	}
	quarantineDir := filepath.Join(d.root, workspaceQuarantineSubdir)
	if err := os.MkdirAll(quarantineDir, 0o700); err != nil {
		return nil, fmt.Errorf("workspace domain: create quarantine %q: %w", quarantineDir, err)
	}
	var applied []Action
	for _, c := range cands {
		dst := filepath.Join(quarantineDir, filepath.Base(c.absPath))
		if !core.CheckPathAccess(core.PathAccessRequest{Surface: "mechanic_workspace", Target: dst, WorkspaceRoot: d.root}).Allowed {
			continue
		}
		if err := os.Rename(c.absPath, dst); err != nil {
			return applied, fmt.Errorf("workspace domain: quarantine judge candidate %q: %w", c.evidence.RelPath, err)
		}
		applied = append(applied, Action{
			Summary:  fmt.Sprintf("%s: %s moved to quarantine (%s)", c.evidence.RelPath, judgeProposalMarker, c.evidence.WhyFlagged),
			Reversal: "restore from " + dst,
		})
	}
	return applied, nil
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
		if !core.CheckPathAccess(core.PathAccessRequest{Surface: "mechanic_workspace", Target: full, WorkspaceRoot: root}).Allowed {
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
	return isScratchArtifact(name)
}

// isScratchArtifact reports whether a base name opts in to the disposable-scratch
// convention (ends in a scratchSuffix, with at least one character before it).
func isScratchArtifact(name string) bool {
	for _, suffix := range scratchSuffixes {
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
			Key:      workspaceQuarantineKey,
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
		if !core.CheckPathAccess(core.PathAccessRequest{Surface: "mechanic_workspace", Target: src, WorkspaceRoot: d.root}).Allowed ||
			!core.CheckPathAccess(core.PathAccessRequest{Surface: "mechanic_workspace", Target: dst, WorkspaceRoot: d.root}).Allowed {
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
	for _, suffix := range scratchSuffixes {
		if len(name) > len(suffix) && strings.HasSuffix(name, suffix) {
			return "disposable scratch artifact (convention: " + suffix + ")"
		}
	}
	return "detritus"
}
