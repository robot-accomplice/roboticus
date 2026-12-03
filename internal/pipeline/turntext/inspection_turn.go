package turntext

import (
	"regexp"
	"strings"
)

// LooksLikeFocusedInspectionTurn detects bounded workspace/filesystem
// inspection. The embedder's inspection head decides (leansInspection, from
// TurnClassification.LeansInspection); a
// literal path parsed from the prompt is the one lexical fact that also counts.
// On abstain (no classification) the turn is not forced onto the inspection
// path. KOP-402 replaced the verb/target word lists that sat here.
func LooksLikeFocusedInspectionTurn(content string, leansInspection bool) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" || IsContextSettingOnlyTurn(lower) || isPriorEvidenceSynthesisTurn(lower) {
		return false
	}
	return leansInspection || len(ExtractInspectionPathCandidates(content)) > 0
}

func isPriorEvidenceSynthesisTurn(lower string) bool {
	return ContainsAnyMarker(lower, []string{"return to the original topic", "original topic"}) &&
		ContainsAnyMarker(lower, []string{"tool-backed facts", "observed docs facts", "previous facts"}) &&
		ContainsAnyMarker(lower, []string{"affect the recommendation", "recommendation", "synthesize", "use those"})
}

// RecallsPriorObservationTurn detects a continuation/correction turn that asks
// the agent to RESTATE or CONTINUE from something it already observed earlier in
// the session — "name one file you observed", "the doc you listed", "continue
// the same task" — as opposed to a fresh inspection directive ("list the files
// in X", "identify the docs you see"). The distinguishing signal is a
// past-tense, second-person reference to the agent's own prior inspection act:
// present-tense "you see"/"you can see" is a fresh look, not a recall, and is
// intentionally excluded. A recall turn is truthfully answerable from the
// conversation, so it must not carry a fresh in-turn inspection-evidence
// obligation. Callers gate this on genuine prior in-session context so a
// first-turn fabrication ("a file I observed" with no inspection ever) is still
// caught.
func RecallsPriorObservationTurn(prompt string) bool {
	lower := strings.ToLower(strings.TrimSpace(prompt))
	if lower == "" {
		return false
	}
	return ContainsAnyMarker(lower, []string{
		"you observed", "you saw", "you found", "you listed",
		"you noted", "you mentioned", "you identified", "you spotted",
		"you reported", "you already", "observed earlier", "saw earlier",
		"listed earlier", "noted earlier", "mentioned earlier",
		"file you observed", "files you observed", "you observed there",
	})
}

var absolutePathCandidateRE = regexp.MustCompile(`/[^\n\r\t,;]+`)

var windowsDrivePathCandidateRE = regexp.MustCompile(`[A-Za-z]:[\\/][^\n\r\t,;]+`)

var uncPathCandidateRE = regexp.MustCompile(`\\\\[^\\/\s]+[\\/][^\n\r\t,;]+`)

var tildePathCandidateRE = regexp.MustCompile(`(?:^|\s)(~(?:[\\/][^\n\r\t,;]+)?)`)

func ExtractInspectionPathCandidates(content string) []string {
	matches := absolutePathCandidateRE.FindAllString(content, -1)
	matches = append(matches, windowsDrivePathCandidateRE.FindAllString(content, -1)...)
	matches = append(matches, uncPathCandidateRE.FindAllString(content, -1)...)
	tildeMatches := tildePathCandidateRE.FindAllStringSubmatch(content, -1)
	if len(matches) == 0 && len(tildeMatches) == 0 {
		return nil
	}
	out := make([]string, 0, len(matches)+len(tildeMatches))
	for _, match := range matches {
		candidate := cleanInspectionPathCandidate(match)
		if strings.Contains(candidate, "/Desktop ") && !strings.Contains(candidate, "/Desktop/") {
			candidate = strings.Replace(candidate, "/Desktop ", "/Desktop/", 1)
		}
		if strings.Contains(candidate, `\Desktop `) && !strings.Contains(candidate, `\Desktop\`) {
			candidate = strings.Replace(candidate, `\Desktop `, `\Desktop\`, 1)
		}
		if candidate != "" {
			out = append(out, candidate)
		}
	}
	for _, match := range tildeMatches {
		if len(match) < 2 {
			continue
		}
		candidate := cleanInspectionPathCandidate(match[1])
		if candidate != "" {
			out = append(out, candidate)
		}
	}
	return out
}

func cleanInspectionPathCandidate(candidate string) string {
	candidate = strings.TrimSpace(candidate)
	candidate = strings.Trim(candidate, "\"'`()[]{}<>")
	candidate = strings.TrimRight(candidate, ".!?")
	lower := strings.ToLower(candidate)
	cutAt := -1
	for _, marker := range []string{
		" and ", " then ", " when ", " where ", " which ", " that ",
		" so ", " but ", " before ", " after ", " report ", " return ",
		" reply ", " provide ", ". report ", ". return ", ". reply ", ". provide ",
	} {
		if idx := strings.Index(lower, marker); idx >= 0 {
			if cutAt < 0 || idx < cutAt {
				cutAt = idx
			}
		}
	}
	if cutAt >= 0 {
		candidate = strings.TrimSpace(candidate[:cutAt])
	}
	return strings.TrimRight(candidate, ".!?")
}
