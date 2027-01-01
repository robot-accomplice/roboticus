package pipeline

import (
	"strings"

	"roboticus/internal/session"
)

// The TOTOF continuation artifact (internal/session/reflection_artifact.go) is the
// turn scaffold the framework feeds the model to finalize an answer from observed
// tool results — sections headed TASK / AUTHORITATIVE OBSERVED RESULTS / KEY TOOL
// OUTCOMES / OPEN ISSUES / FINALIZATION INSTRUCTION. A weak local model often
// ECHOES that artifact AS its answer instead of synthesizing from it (recorded dev
// session_messages: "FINALIZATION INSTRUCTION\n...", "TASK\n...\nAUTHORITATIVE
// OBSERVED RESULTS\n- ..."). That is the same answer-fidelity defect class as the
// "[Memory Index]" scaffold leak (see turntext/framework_scaffold_output_filter.go): internal
// turn scaffolding must never be delivered as the reply.
//
// sanitizeContinuationArtifactScaffold recovers fidelity at the finalization seam,
// mirroring turntext.SanitizeFrameworkMemoryScaffold's contract:
//   - DEFECT 1 (single leaked header + real synthesis): the model prefixed one
//     scaffold header onto an authored answer; strip the leading header line and
//     preserve the synthesis.
//   - DEFECT 2 (multi-section full echo): the answer is just the artifact — two or
//     more section headers and no synthesis; blank it (isLeak=true) so the seam's
//     synthesize-from-observation recovery delivers a clean answer from the real
//     tool output instead of the scaffold.
//
// The transform is inert unless the FIRST non-empty line IS a TOTOF header line
// (the leak signature), so a normal answer that merely mentions "task" in prose is
// never touched — the load-bearing over-strip guard.

// lineIsTOTOFHeaderLine reports whether a line is a leaked TOTOF section header:
// its trimmed text equals a header exactly, or begins with "<HEADER>:" (the
// model's colon-restatement form, e.g. "TASK: <echoed task>"). Matching is
// case-sensitive because the artifact emits fixed uppercase labels; that keeps a
// lowercase prose mention of the word ("The task is...") from matching.
func lineIsTOTOFHeaderLine(line string) bool {
	t := strings.TrimSpace(line)
	if t == "" {
		return false
	}
	for _, h := range session.TOTOFSectionHeaders {
		if t == h || strings.HasPrefix(t, h+":") {
			return true
		}
	}
	return false
}

func sanitizeContinuationArtifactScaffold(content string) (cleaned string, isLeak bool) {
	lines := strings.Split(content, "\n")

	firstIdx := -1
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			firstIdx = i
			break
		}
	}
	// Trigger only when the answer LEADS with a TOTOF header line. Anything else is
	// a normal answer and is returned untouched.
	if firstIdx < 0 || !lineIsTOTOFHeaderLine(lines[firstIdx]) {
		return content, false
	}

	headerCount := 0
	for _, l := range lines {
		if lineIsTOTOFHeaderLine(l) {
			headerCount++
		}
	}

	// Two or more section headers means the model reproduced the multi-section
	// artifact itself — a non-answer. Blank it; the finalization seam's
	// synthesize-from-observation recovery owns delivering a clean reply.
	if headerCount >= 2 {
		return "", true
	}

	// Exactly one leaked header (DEFECT 1): drop the header line and any blank lines
	// beneath it; the model's authored synthesis follows.
	residueStart := firstIdx + 1
	for residueStart < len(lines) && strings.TrimSpace(lines[residueStart]) == "" {
		residueStart++
	}
	residue := strings.TrimSpace(strings.Join(lines[residueStart:], "\n"))
	if residue == "" {
		return "", true
	}
	return residue, false
}
