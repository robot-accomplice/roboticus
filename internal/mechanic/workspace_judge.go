// workspace_judge.go — bounded grounding-judge escalation for the WORKSPACE
// domain's AMBIGUOUS file classes (v1.3.0).
//
// The mechanical-detritus path (workspace_domain.go) flags ONLY unambiguous
// OS/editor cruft by signature. This file adds the deferred slice the charter
// named: genuinely AMBIGUOUS files — abandoned test fixtures and orphaned vault
// notes — that could be detritus OR the operator's working files. A deterministic
// signature cannot tell those apart, and matching on names to try is precisely how an earlier
// cleanup over-matched, so a NARROW, bounded grounding-judge call classifies them.
//
// SAFETY MODEL (defense in depth, every layer fails toward keeping the file):
//  1. CANDIDACY is structural and conservative — never by name/codename. A file
//     becomes a candidate only on a structural signal (a stale vault note with
//     ZERO inbound backlinks; a stale workspace file carrying the fixture
//     structural marker). Recent files, backlinked notes, and ordinary content
//     never even reach the judge.
//  2. The judge can ONLY add to Proposed, and ONLY on a HIGH-confidence
//     "detritus/abandoned" verdict. Working-file, low-confidence, and error
//     verdicts keep the operator's file.
//  3. Proposed items follow the SAME propose→confirm→move-to-quarantine flow as
//     mechanical detritus (TierProposeOnly). The judge NEVER causes an apply by
//     itself — apply still requires the operator's confirm through the shell.
//     Nothing is ever hard-deleted.
//
// GRACEFUL DEGRADATION: when no judge is wired (nil), no ambiguous candidates are
// gathered and the domain behaves exactly as the mechanical-only domain. The
// judge is purely additive.

package mechanic

import (
	"context"
	"roboticus/internal/textutil"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	// judgeProposalMarker tags every Action the grounding judge contributes so the
	// operator can tell a judgment call apart from a mechanical-signature match,
	// and so reports/tests can isolate the escalated proposals.
	judgeProposalMarker = "(grounding-judge)"

	// fixtureStructuralMarker is the structural signal for an abandoned
	// test-fixture-shaped file: a self-declaration line that seeded fixtures carry
	// in their content. Candidacy is by this CONTENT shape, never by file name —
	// so a file named "fixture.txt" with ordinary content is NOT a candidate, and
	// a file with any name carrying this marker IS. This keeps the test-fixture
	// class structural: never match on names or codenames, only on the marker.
	fixtureStructuralMarker = "roboticus-test-fixture: do-not-ship"

	// judgeStaleness is how old (by mtime) a file must be before it can become an
	// ambiguous candidate. Recently-touched files are active work by definition and
	// are never escalated, regardless of structure.
	judgeStaleness = 30 * 24 * time.Hour

	// judgeDetritusThreshold is the minimum confidence for a "detritus/abandoned"
	// verdict to be proposed. Calibration note: set high (0.85) deliberately — a
	// false positive MOVES the operator's file, so the judge must be near-certain.
	// Anything below this keeps the file. The propose→confirm flow is a second
	// gate, but the threshold ensures we don't even surface a weak guess.
	judgeDetritusThreshold = 0.85

	// judgeSnippetBytes bounds the content snippet handed to the judge. The judge
	// is a bounded classification call, not a document reader; a small head is
	// enough to disambiguate and keeps the LLM cost/latency bounded.
	judgeSnippetBytes = 1024

	// fixtureScanBytes bounds how much of a workspace file we read to look for the
	// fixture structural marker, so a huge binary is not slurped into memory.
	fixtureScanBytes = 4096
)

// VerdictClassification is the judge's call on an ambiguous file.
type VerdictClassification string

const (
	// VerdictDetritus: the file is abandoned/detritus and may be proposed for
	// quarantine (only when Confidence >= judgeDetritusThreshold).
	VerdictDetritus VerdictClassification = "detritus"
	// VerdictWorkingFile: the file is (or may be) the operator's working file and
	// must be kept. The fail-safe default for anything uncertain.
	VerdictWorkingFile VerdictClassification = "working_file"
)

// FileEvidence is the bounded case presented to the judge for ONE candidate.
// stdlib/narrow types only — the domain never hands the judge an open file handle
// or unbounded content.
type FileEvidence struct {
	// Name is the file's base name (display only; candidacy was already decided
	// structurally — the judge must NOT classify on the name).
	Name string
	// RelPath is the candidate path relative to the scanned root (workspace or
	// vault), used to build the proposal and the quarantine move.
	RelPath string
	// SizeBytes / ModTime are coarse structural facts.
	SizeBytes int64
	ModTime   time.Time
	// Snippet is a bounded head of the file content (<= judgeSnippetBytes).
	Snippet string
	// WhyFlagged states the structural signal that made this a candidate, so the
	// judge adjudicates the right question.
	WhyFlagged string
}

// FileVerdict is the judge's bounded answer. Only Classification==VerdictDetritus
// with Confidence >= judgeDetritusThreshold ever leads to a proposal; everything
// else keeps the file.
type FileVerdict struct {
	Classification VerdictClassification
	Confidence     float64
	Reason         string
}

// proposeDetritus reports whether this verdict clears BOTH gates (correct
// classification AND high confidence) to be proposed for quarantine.
func (v FileVerdict) proposeDetritus() bool {
	return v.Classification == VerdictDetritus && v.Confidence >= judgeDetritusThreshold
}

// WorkspaceJudge is the NARROW seam the workspace domain needs to classify an
// ambiguous file. The daemon wires a concrete adapter over the existing
// grounding-judge/LLM; the domain depends only on this interface. A nil judge
// disables the ambiguous classes entirely (graceful degradation).
type WorkspaceJudge interface {
	ClassifyFile(ctx context.Context, ev FileEvidence) (FileVerdict, error)
}

// ambiguousCandidate is one file nominated for judge classification: where it
// lives (which root it is relative to) and the evidence to present.
type ambiguousCandidate struct {
	// absPath is the file's absolute path (for reading + the quarantine move).
	absPath string
	// root is the scan root absPath is contained in (workspace root for fixtures,
	// vault root for orphan notes). The quarantine move always lands under the
	// WORKSPACE root regardless, so a vault candidate is moved out of the vault.
	root     string
	evidence FileEvidence
}

// wikilinkRE matches Obsidian [[target]] / [[target|display]] links. Mirrors the
// vault parser's convention (internal/agent/obsidian.go) without importing it, so
// the domain stays self-contained and temp-dir testable.
var wikilinkRE = regexp.MustCompile(`\[\[([^\]]+)\]\]`)

// gatherAmbiguousCandidates collects the structurally-flagged ambiguous files for
// judge classification. It returns nothing when no judge is wired or when neither
// class produces a candidate. It NEVER reads/flags by name; every gate is
// structural (content marker, backlink count, staleness).
func (d workspaceDomain) gatherAmbiguousCandidates() []ambiguousCandidate {
	if d.judge == nil {
		return nil
	}
	var out []ambiguousCandidate
	out = append(out, d.gatherFixtureCandidates()...)
	out = append(out, d.gatherOrphanVaultCandidates()...)
	return out
}

// gatherFixtureCandidates finds stale workspace-root files (non-recursive) that
// carry the fixture structural marker. Mechanical detritus is excluded (it has
// its own path); directories, dotfiles, and the quarantine dir are skipped.
func (d workspaceDomain) gatherFixtureCandidates() []ambiguousCandidate {
	root := strings.TrimSpace(d.root)
	if root == "" {
		return nil
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []ambiguousCandidate
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasPrefix(name, ".") || isDetritus(name) {
			continue
		}
		full := filepath.Join(root, name)
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || isCloudPlaceholder(info) {
			continue
		}
		if !isStale(info.ModTime()) {
			continue
		}
		head := readHead(full, fixtureScanBytes)
		if !strings.Contains(head, fixtureStructuralMarker) {
			continue
		}
		out = append(out, ambiguousCandidate{
			absPath: full,
			root:    root,
			evidence: FileEvidence{
				Name:       name,
				RelPath:    name,
				SizeBytes:  info.Size(),
				ModTime:    info.ModTime(),
				Snippet:    clip(head, judgeSnippetBytes),
				WhyFlagged: "stale workspace file carrying the test-fixture structural marker",
			},
		})
	}
	return out
}

// gatherOrphanVaultCandidates finds vault .md notes that are stale AND have ZERO
// inbound backlinks (no other note links to them). Backlink targets are computed
// from the whole vault so a linked note is never a candidate even if stale.
func (d workspaceDomain) gatherOrphanVaultCandidates() []ambiguousCandidate {
	vault := strings.TrimSpace(d.vaultRoot)
	if vault == "" {
		return nil
	}
	notes, err := scanVaultNotes(vault)
	if err != nil || len(notes) == 0 {
		return nil
	}
	backlinked := inboundBacklinkTargets(notes)

	var out []ambiguousCandidate
	for _, n := range notes {
		if backlinked[n.linkKey] {
			continue // referenced by another note — never a candidate
		}
		if len(n.outgoing) > 0 {
			// The note links OUT to other notes: it participates in the link graph
			// (e.g. an index / map-of-content / hub note). A truly orphaned note is
			// ISOLATED — no inbound AND no outbound links — so a connected note is
			// never a candidate. This keeps the gate conservative and avoids flagging
			// legitimate hub notes.
			continue
		}
		if !isStale(n.modTime) {
			continue // active work
		}
		out = append(out, ambiguousCandidate{
			absPath: n.absPath,
			root:    vault,
			evidence: FileEvidence{
				Name:       n.base,
				RelPath:    n.relPath,
				SizeBytes:  n.size,
				ModTime:    n.modTime,
				Snippet:    clip(n.content, judgeSnippetBytes),
				WhyFlagged: "stale vault note with no inbound backlinks (orphaned)",
			},
		})
	}
	return out
}

// vaultNote is a minimal parsed note for orphan detection.
type vaultNote struct {
	absPath  string
	relPath  string
	base     string
	linkKey  string // lowercased base-without-extension; the [[target]] match key
	content  string
	size     int64
	modTime  time.Time
	outgoing []string // lowercased link targets this note references
}

// scanVaultNotes walks the vault for .md files (skipping dotdirs) and parses each
// note's outgoing wikilinks. Bounded content read per note for the snippet.
func scanVaultNotes(vault string) ([]vaultNote, error) {
	var notes []vaultNote
	err := filepath.Walk(vault, func(path string, fi os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if fi.IsDir() {
			if fi.Name() != filepath.Base(vault) && strings.HasPrefix(fi.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.EqualFold(filepath.Ext(fi.Name()), ".md") {
			return nil
		}
		if isCloudPlaceholder(fi) {
			return nil
		}
		content := readHead(path, fixtureScanBytes)
		rel, _ := filepath.Rel(vault, path)
		base := fi.Name()
		notes = append(notes, vaultNote{
			absPath:  path,
			relPath:  filepath.ToSlash(rel),
			base:     base,
			linkKey:  strings.ToLower(strings.TrimSuffix(base, filepath.Ext(base))),
			content:  content,
			size:     fi.Size(),
			modTime:  fi.ModTime(),
			outgoing: outgoingLinkKeys(content),
		})
		return nil
	})
	return notes, err
}

// outgoingLinkKeys extracts the lowercased link targets ([[target]] or
// [[target|display]], minus any #heading) referenced in note content.
func outgoingLinkKeys(content string) []string {
	matches := wikilinkRE.FindAllStringSubmatch(content, -1)
	out := make([]string, 0, len(matches))
	for _, m := range matches {
		target := m[1]
		if i := strings.IndexByte(target, '|'); i >= 0 {
			target = target[:i]
		}
		if i := strings.IndexByte(target, '#'); i >= 0 {
			target = target[:i]
		}
		target = strings.ToLower(strings.TrimSpace(target))
		if target != "" {
			out = append(out, target)
		}
	}
	return out
}

// inboundBacklinkTargets returns the set of note link-keys that ANY note links
// to. A note whose key is in this set has at least one inbound backlink.
func inboundBacklinkTargets(notes []vaultNote) map[string]bool {
	targets := make(map[string]bool)
	for _, n := range notes {
		for _, t := range n.outgoing {
			targets[t] = true
		}
	}
	return targets
}

// isStale reports whether mtime is older than the staleness window.
func isStale(mtime time.Time) bool {
	return time.Since(mtime) >= judgeStaleness
}

// readHead returns up to max bytes from the head of a file; "" on any error.
func readHead(path string, maxLen int) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, maxLen)
	n, _ := f.Read(buf)
	if n <= 0 {
		return ""
	}
	return string(buf[:n])
}

// clip truncates s to at most max bytes.
func clip(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	return textutil.TruncateBytes(s, maxLen)
}
