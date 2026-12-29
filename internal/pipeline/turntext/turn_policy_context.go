package turntext

import (
	"regexp"
	"strings"
)

var spelledOutTokenPattern = regexp.MustCompile(`(?i)\b[a-z](?:-[a-z]){2,}\b`)

func LooksLikeSourceDatasetContinuation(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" || len(strings.Fields(lower)) > 18 {
		return false
	}
	if strings.Contains(lower, "dataset") || strings.Contains(lower, "data set") {
		return true
	}
	if strings.Contains(lower, "source") || strings.Contains(lower, "sources") {
		return ContainsAnyMarker(lower, []string{"show", "give", "list", "include", "used", "using", "cite", "citation"})
	}
	if strings.Contains(lower, "evidence") {
		return ContainsAnyMarker(lower, []string{"show", "give", "list", "include", "used", "using"})
	}
	return false
}

func LooksLikeCorrectionTurn(content string) bool {
	lower := strings.ToLower(strings.TrimSpace(content))
	if lower == "" {
		return false
	}
	cues := []string{
		"i asked",
		"i meant",
		"i said",
		"you heard",
		"you misheard",
		"misheard",
		"misspelled",
		"spelled",
		"pronounced",
		"correction",
		"wires crossed",
		"there is no",
	}
	for _, cue := range cues {
		if strings.Contains(lower, cue) {
			return true
		}
	}
	if spelledOutTokenPattern.MatchString(lower) && ContainsAnyMarker(lower, []string{
		"name is",
		"spelled",
		"not ",
		"instead",
		"correct",
	}) {
		return true
	}
	return strings.HasPrefix(lower, "no, ") || strings.HasPrefix(lower, "actually, ")
}
