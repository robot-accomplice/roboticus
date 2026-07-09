package pipeline

import "strings"

// Foundation RCA CC-2: a weak model echoes the framework's injected memory/executive scaffold
// (the [Memory Index] / [Active Memory] / [Working State] / TOTOF blocks) as its answer. The
// legacy sanitize* filters recover this by RE-RECOGNIZING rendered markers with an exact-prefix
// match ("[Memory Index"), so any reshaped or repositioned echo leaks silently. This filter
// strips by PROVENANCE instead: it matches the answer against the ACTUAL scaffold strings
// injected into this turn's prompt, so a verbatim echo is caught wherever it appears, not only
// as a leading block. It runs BEFORE the legacy filters, which remain as a secondary pass for
// the paraphrase case they already handle (belt-and-suspenders, no fidelity regression).

// minProvenanceLineLen is the shortest injected-scaffold line treated as a provenance signal. A
// short generic line could coincidentally appear in a genuine answer; distinctive scaffold lines
// (bracket headers, "(recall: <hash>)" entries, executive-state bullets) are long, so a length
// floor avoids stripping authored prose.
const minProvenanceLineLen = 16

// scaffoldProvenanceStrings returns the framework-scaffold strings injected into this turn's
// prompt — the ground truth for detecting an echo, taken from the session fields the context
// builder rendered into the model prompt.
func scaffoldProvenanceStrings(session *Session) []string {
	if session == nil {
		return nil
	}
	var out []string
	for _, s := range []string{session.MemoryContext(), session.MemoryIndex(), session.TurnExecutionNote()} {
		if strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// stripScaffoldByProvenance removes lines the model copied verbatim from the injected scaffold.
// Returns isDump when the answer is substantially a scaffold reproduction (the caller routes it
// to non-answer recovery); otherwise returns the answer with any leaked scaffold lines removed
// and authored prose preserved (answer fidelity).
func stripScaffoldByProvenance(answer string, scaffolds []string) (cleaned string, isDump bool) {
	scaffoldLines := make(map[string]struct{})
	for _, sc := range scaffolds {
		for _, ln := range strings.Split(sc, "\n") {
			if t := strings.TrimSpace(ln); len(t) >= minProvenanceLineLen {
				scaffoldLines[t] = struct{}{}
			}
		}
	}
	if len(scaffoldLines) == 0 {
		return answer, false
	}

	kept := make([]string, 0, strings.Count(answer, "\n")+1)
	matched, nonBlank := 0, 0
	for _, ln := range strings.Split(answer, "\n") {
		t := strings.TrimSpace(ln)
		if t == "" {
			kept = append(kept, ln)
			continue
		}
		nonBlank++
		if _, ok := scaffoldLines[t]; ok {
			matched++
			continue // drop the leaked scaffold line
		}
		kept = append(kept, ln)
	}

	// Substantially a scaffold reproduction: a clear majority of the answer's content lines are
	// verbatim injected scaffold (and at least two such lines — a single coincidental match is
	// not a dump). Route to non-answer recovery rather than deliver the framework's own context.
	if matched >= 2 && matched*2 >= nonBlank {
		return "", true
	}
	return strings.TrimSpace(strings.Join(kept, "\n")), false
}
