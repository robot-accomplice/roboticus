package turntext

import (
	"regexp"
	"strings"
)

// Framework memory scaffolding (the "[Memory Index ...]" handle and the raw
// recalled-record lines it lists) is CONTEXT injected for the model to consume,
// never the user-facing answer. Two recorded-state defects let it leak into the
// stored/delivered assistant message:
//
//   - DEFECT 1 (scaffold-leak-into-output): the model prefixes the whole
//     "[Memory Index ...]" block onto its real answer, so the durable
//     session_messages row carries the framework scaffold ahead of the prose.
//   - DEFECT 2 (recall-raw-record-dump): the model echoes the raw recalled
//     records AS the entire answer (the "[Memory Index" header, "- [TAG] ..."
//     record lines, and "(recall: <hash>)" tails), surfacing internal
//     turn-metadata as the reply instead of synthesizing one.
//
// Both collapse to the same finalization seam: SanitizeFrameworkMemoryScaffold
// strips a leading scaffold block (DEFECT 1, answer-fidelity recovery: a genuine
// answer trailing the records is preserved) and reports whether what remains is
// still substantially a raw record dump (DEFECT 2), so the caller can treat it
// as a NON-answer and route it through the existing empty-final-response
// handling rather than delivering the dump.

// memoryScaffoldHeaderPrefix is the literal head of every "[Memory Index ...]"
// block emitted by the two injection sites (agenttools.renderMemoryIndex and
// stageMemoryRetrieval's empty-index fallback). Matching on this prefix covers
// both the "— call recall_memory(id) ..." and "No memories stored yet" variants
// without duplicating their full sentence text. It is also the ONLY trigger for
// any stripping: content that does not begin with this prefix is returned
// untouched, which keeps the transform inert for normal answers.
const memoryScaffoldHeaderPrefix = "[Memory Index"

// frameworkContextSectionHeaders are the bracketed section labels the structured
// context assembler injects ahead of the model (memory.AssembledContext.Format
// and the [Memory Index] block). When the index scaffold leaks into the answer,
// these section headers and the recalled-evidence bullets under them leak with
// it (recorded row c17e20f4: "[Gaps]" and the evidence list trail the record
// block). They are peeled only inside a confirmed leading "[Memory Index" block;
// a line equal to one of these labels otherwise has no effect because stripping
// never starts without the index header.
var frameworkContextSectionHeaders = []string{
	"[Active Memory]",
	"[Working State]",
	"[Retrieved Evidence]",
	"[Freshness Risks]",
	"[Gaps]",
	"[Contradictions]",
}

func lineIsFrameworkContextSectionHeader(trimmed string) bool {
	for _, h := range frameworkContextSectionHeaders {
		if strings.HasPrefix(trimmed, h) {
			return true
		}
	}
	return false
}

// recallTailRe matches the "(recall: <hash>)" tail that renderMemoryIndex
// appends to every recalled-record line. The hash is the source-id handle, so
// its presence is a strong machine-format signal that a line is a raw record
// rather than authored prose.
var recallTailRe = regexp.MustCompile(`\(recall:\s*[0-9a-f]{6,}\)`)

// memoryRecordLineRe matches a recalled-record list line as rendered into the
// index: a "- " bullet optionally carrying a "[tag]" category, terminated by a
// "(recall: <hash>)" tail. Used to peel the contiguous record block that
// follows the scaffold header (DEFECT 1) and to measure dump dominance
// (DEFECT 2).
var memoryRecordLineRe = regexp.MustCompile(`^-\s+(\[[^\]]+\]\s*)?.*` + `\(recall:\s*[0-9a-f]{6,}\)\s*$`)

// lineIsMemoryScaffold reports whether a single line is framework memory
// scaffolding: the index header, a recalled-record line, or a fragment carrying
// a "(recall: <hash>)" handle. It is intentionally narrow — a normal answer that
// merely mentions the word "memory" or contains an ordinary "- " bullet has
// neither the header prefix nor a recall-hash handle, so it is not matched (the
// load-bearing over-strip guard).
func lineIsMemoryScaffold(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	if strings.HasPrefix(trimmed, memoryScaffoldHeaderPrefix) {
		return true
	}
	if memoryRecordLineRe.MatchString(trimmed) {
		return true
	}
	// A continuation fragment of a wrapped record line still carries the recall
	// handle; the renderer truncates summaries so a record can span the bullet
	// line plus a tail fragment.
	return recallTailRe.MatchString(trimmed)
}

// SanitizeFrameworkMemoryScaffold strips a leading framework memory-scaffold
// block from assistant output and reports whether what remains is still
// substantially a raw recalled-record dump.
//
// Behavior:
//   - If the content does not begin with the "[Memory Index" header, it is
//     returned unchanged with isDump=false (the common, normal-answer path).
//   - Otherwise the leading contiguous scaffold block (header + record lines +
//     wrapped record fragments, plus the renderer's trailing guidance prose) is
//     removed. A genuine answer authored after the block is preserved verbatim
//     (DEFECT 1 answer-fidelity recovery).
//   - If, after stripping, nothing authored remains — empty, or the residue is
//     still dominated by record-format lines — isDump=true is returned so the
//     caller treats the turn as a non-answer (DEFECT 2).
func SanitizeFrameworkMemoryScaffold(content string) (cleaned string, isDump bool) {
	if !strings.HasPrefix(strings.TrimSpace(content), memoryScaffoldHeaderPrefix) {
		return content, false
	}

	lines := strings.Split(content, "\n")

	// Find the END of the leading scaffold block. Records are NOT one line each:
	// renderMemoryIndex truncates a summary but the summary text itself can carry
	// embedded newlines, so a single record spans its "- " bullet down to a later
	// line bearing the "(recall: <hash>)" tail, with arbitrary record prose in
	// between (recorded row c17e20f4: multi-line LRU/nil-slice records). Per-line
	// "is this authored?" classification therefore stops too early inside a
	// record. The reliable block boundary is the LAST framework-scaffold marker:
	// the last recall handle, record bullet, guidance line, or injected bracket
	// section header. Everything strictly after it is the model's authored answer.
	// Markers are lines that can ONLY be scaffold, never authored answer prose:
	// the index header, any "(recall: <hash>)" handle (every record terminates in
	// one), the renderer's fixed guidance sentences, and the injected bracket
	// section headers. A bare "- " bullet is intentionally NOT a marker — the
	// genuine answer may contain its own bullet list (recorded row c17e20f4:
	// "- **Safety**: ..."), and a record's trailing handle already anchors the
	// block end past any tail-less "- Retrieve: ..." continuation bullet.
	lastMarker := 0 // header line, confirmed by the prefix check
	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if recallTailRe.MatchString(trimmed) ||
			isMemoryGuidanceProse(trimmed) ||
			lineIsFrameworkContextSectionHeader(trimmed) {
			lastMarker = idx
		}
	}

	// The last hard marker can be an injected bracket section header (e.g.
	// "[Gaps]") whose OWN content bullets follow it with no recall handle. Those
	// bullets are still scaffold, while the genuine answer always begins with a
	// non-bullet sentence. Drop leading blank / "- " bullet lines from the residue
	// head so a trailing "[Gaps]\n- No past experiences ..." block does not leak;
	// stop at the first authored (non-bullet) line.
	residueLines := lines[lastMarker+1:]
	start := 0
	for start < len(residueLines) {
		trimmed := strings.TrimSpace(residueLines[start])
		if trimmed == "" || strings.HasPrefix(trimmed, "- ") {
			start++
			continue
		}
		break
	}
	residue := strings.TrimSpace(strings.Join(residueLines[start:], "\n"))
	if residue == "" {
		return "", true
	}

	// A genuine answer remains. But the residue can itself still be record-format
	// (the dump never gave way to prose — e.g. wrapped record fragments the peel
	// could not attribute). If the residue is still dominated by record/handle
	// lines, treat the whole turn as a dump rather than delivering record noise.
	if residueIsRecordDominated(residue) {
		return "", true
	}
	return residue, false
}

// memoryGuidancePhrases are the fixed instructional sentences renderMemoryIndex
// appends after the record list. They are framework scaffolding, not an answer,
// so they are peeled with the record block.
var memoryGuidancePhrases = []string{
	"when asked about a specific topic",
	"call recall_memory",
	"never fabricate, synthesize, or guess at memory content",
	"use recall_memory(query) to check",
	"memories will accumulate as conversations continue",
}

func isMemoryGuidanceProse(trimmedLower string) bool {
	lower := strings.ToLower(trimmedLower)
	for _, phrase := range memoryGuidancePhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

// residueIsRecordDominated reports whether the non-blank lines of the residue
// are mostly framework record/handle lines. The threshold is a strict majority:
// a single recalled fragment embedded in a real answer must not condemn it, but
// content that is still mostly records is a dump.
func residueIsRecordDominated(residue string) bool {
	lines := strings.Split(residue, "\n")
	var total, record int
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		total++
		if lineIsMemoryScaffold(line) {
			record++
		}
	}
	if total == 0 {
		return true
	}
	return record*2 > total
}
