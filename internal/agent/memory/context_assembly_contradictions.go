// Code organization: part of package memory, split from context_assembly.go (~500-line cap).
package memory

import (
	"fmt"
	"kopos/internal/session"
	"sort"
	"strings"
)

func detectStructuredContradictions(evidence []Evidence) []session.ContradictionEvidence {
	if len(evidence) < 2 {
		return nil
	}
	seen := make(map[string]struct{})
	contradictions := detectValueConflictContradictions(evidence, seen)
	contradictions = append(contradictions, detectScoreSpreadContradictions(evidence, seen)...)
	return contradictions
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

func detectScoreSpreadContradictions(evidence []Evidence, seen map[string]struct{}) []session.ContradictionEvidence {
	byTier := make(map[MemoryTier][]Evidence)
	for _, e := range evidence {
		byTier[e.SourceTier] = append(byTier[e.SourceTier], e)
	}
	var contradictions []session.ContradictionEvidence
	for tier, entries := range byTier {
		if len(entries) < 3 {
			continue
		}
		spread := scoreSpread(entries)
		if spread <= 0.5 {
			continue
		}
		key := "score_spread|" + tier.String()
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		items := make([]string, 0, min(3, len(entries)))
		for _, e := range entries[:min(3, len(entries))] {
			items = append(items, truncateForArtifact(e.Content, 160))
		}
		contradictions = append(contradictions, session.ContradictionEvidence{
			Kind:          "score_spread",
			Topic:         tier.String(),
			Summary:       fmt.Sprintf("%s tier: high score spread (%.2f), evidence may be inconsistent", tier, spread),
			EvidenceItems: items,
		})
	}
	return contradictions
}

func scoreSpread(entries []Evidence) float64 {
	maxScore, minScore := entries[0].Score, entries[0].Score
	for _, e := range entries[1:] {
		if e.Score > maxScore {
			maxScore = e.Score
		}
		if e.Score < minScore {
			minScore = e.Score
		}
	}
	return maxScore - minScore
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
