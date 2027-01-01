package memory

import (
	"strings"
	"unicode"

	"roboticus/internal/db"
)

var inspirationStopwords = map[string]struct{}{
	"the": {}, "and": {}, "for": {}, "with": {}, "your": {}, "into": {},
	"from": {}, "that": {}, "this": {}, "have": {}, "will": {}, "are": {},
	"you": {}, "not": {}, "but": {}, "can": {}, "about": {}, "some": {},
	"start": {}, "idea": {}, "ideas": {}, "step": {}, "next": {},
}

// isDuplicateInspirationIdea reports whether cand duplicates a recently proposed idea
// (pending, surfaced, accepted, or rejected) by either:
//  1. citing zero new evidence refs beyond what recent ideas already cited, or
//  2. exceeding similarityThreshold on Jaccard token overlap of normalized title + next_step.
func isDuplicateInspirationIdea(cand db.InspirationDedupCandidate, recent []db.InspirationDedupCandidate, similarityThreshold float64) bool {
	if len(recent) == 0 {
		return false
	}
	recentRefs := make(map[string]struct{})
	for _, prev := range recent {
		for _, ref := range prev.EvidenceRefs {
			recentRefs[strings.TrimSpace(ref)] = struct{}{}
		}
	}
	if len(cand.EvidenceRefs) > 0 {
		allCovered := true
		for _, ref := range cand.EvidenceRefs {
			if _, ok := recentRefs[strings.TrimSpace(ref)]; !ok {
				allCovered = false
				break
			}
		}
		if allCovered {
			return true
		}
	}
	return isTokenDuplicateInspirationIdea(cand, recent, similarityThreshold)
}

func isTokenDuplicateInspirationIdea(cand db.InspirationDedupCandidate, recent []db.InspirationDedupCandidate, similarityThreshold float64) bool {
	if len(recent) == 0 || similarityThreshold <= 0 {
		return false
	}
	candTokens := inspirationTokens(cand.Title + " " + cand.NextStep)
	if len(candTokens) == 0 {
		return false
	}
	for _, prev := range recent {
		prevTokens := inspirationTokens(prev.Title + " " + prev.NextStep)
		if inspirationJaccard(candTokens, prevTokens) >= similarityThreshold {
			return true
		}
	}
	return false
}

func inspirationTokens(s string) map[string]struct{} {
	fields := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
	out := make(map[string]struct{}, len(fields))
	for _, f := range fields {
		if len(f) < 3 {
			continue
		}
		if _, stop := inspirationStopwords[f]; stop {
			continue
		}
		out[f] = struct{}{}
	}
	return out
}

func inspirationJaccard(a, b map[string]struct{}) float64 {
	if len(a) == 0 || len(b) == 0 {
		return 0
	}
	inter := 0
	for tok := range a {
		if _, ok := b[tok]; ok {
			inter++
		}
	}
	union := len(a) + len(b) - inter
	if union == 0 {
		return 0
	}
	return float64(inter) / float64(union)
}
