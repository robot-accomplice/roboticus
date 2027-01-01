// Code organization: part of package memory, split from context_assembly.go (~500-line cap).
package memory

import (
	"fmt"
	"roboticus/internal/session"
	"sort"
	"strings"
)

func detectStructuredContradictions(evidence []Evidence) []session.ContradictionEvidence {
	if len(evidence) < 2 {
		return nil
	}
	seen := make(map[string]struct{})
	return detectValueConflictContradictions(evidence, seen)
}

func detectValueConflictContradictions(evidence []Evidence, seen map[string]struct{}) []session.ContradictionEvidence {
	var contradictions []session.ContradictionEvidence
	for i := 0; i < len(evidence); i++ {
		for j := i + 1; j < len(evidence); j++ {
			shared := contradictionSharedKeywords(evidence[i].Content, evidence[j].Content)
			if len(shared) < 2 || !contradictionHasConflictingDiscriminator(evidence[i].Content, evidence[j].Content) {
				continue
			}
			topic := strings.Join(shared[:min(3, len(shared))], ", ")
			key := "value_conflict|" + topic
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			contradictions = append(contradictions, session.ContradictionEvidence{
				Kind:           "value_conflict",
				Topic:          topic,
				Summary:        fmt.Sprintf("%s evidence disagrees across retrieved items", topic),
				SharedKeywords: append([]string(nil), shared...),
				EvidenceItems: []string{
					truncateForArtifact(evidence[i].Content, 160),
					truncateForArtifact(evidence[j].Content, 160),
				},
			})
		}
	}
	return contradictions
}

func renderContradictions(contradictions []session.ContradictionEvidence) string {
	if len(contradictions) == 0 {
		return ""
	}
	lines := make([]string, 0, len(contradictions))
	for _, contradiction := range contradictions {
		summary := strings.TrimSpace(contradiction.Summary)
		if summary == "" {
			continue
		}
		lines = append(lines, "- "+summary)
	}
	return strings.Join(lines, "\n")
}

func contradictionSharedKeywords(left, right string) []string {
	leftSet := contradictionKeywordSet(left)
	rightSet := contradictionKeywordSet(right)
	var shared []string
	for kw := range leftSet {
		if _, ok := rightSet[kw]; ok {
			shared = append(shared, kw)
		}
	}
	sort.Strings(shared)
	return shared
}

func contradictionKeywordSet(text string) map[string]struct{} {
	stop := map[string]struct{}{
		"the": {}, "and": {}, "for": {}, "with": {}, "that": {}, "this": {},
		"from": {}, "into": {}, "what": {}, "when": {}, "where": {}, "which": {},
		"why": {}, "how": {}, "version": {}, "specified": {}, "current": {},
		"policy": {}, "source": {}, "evidence": {},
	}
	out := make(map[string]struct{})
	for _, token := range strings.Fields(strings.ToLower(text)) {
		token = strings.Trim(token, ".,:;!?()[]{}\"'")
		if len(token) < 4 {
			continue
		}
		if _, skip := stop[token]; skip {
			continue
		}
		out[token] = struct{}{}
	}
	return out
}

func contradictionHasConflictingDiscriminator(left, right string) bool {
	leftTokens := contradictionDiscriminatorTokens(left)
	rightTokens := contradictionDiscriminatorTokens(right)
	if len(leftTokens) == 0 || len(rightTokens) == 0 {
		return false
	}
	if strings.Join(leftTokens, "|") == strings.Join(rightTokens, "|") {
		return false
	}
	return true
}

func contradictionDiscriminatorTokens(text string) []string {
	var out []string
	for _, token := range strings.Fields(strings.ToLower(text)) {
		token = strings.Trim(token, ".,:;!?()[]{}\"'")
		if token == "" {
			continue
		}
		if contradictionLooksNumeric(token) || contradictionLooksVersion(token) {
			out = append(out, token)
		}
	}
	return out
}

func contradictionLooksNumeric(token string) bool {
	if token == "" {
		return false
	}
	for _, r := range token {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func contradictionLooksVersion(token string) bool {
	if strings.HasPrefix(token, "v") && len(token) > 1 && contradictionLooksNumeric(token[1:]) {
		return true
	}
	return strings.Contains(token, "version")
}
