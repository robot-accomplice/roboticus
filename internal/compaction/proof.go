package compaction

import (
	"strings"

	"roboticus/internal/llm"
)

// loadBearingTokens returns every DISTINCT load-bearing token across the source
// messages, in first-seen order, using the single-source floor. This is the set
// the proof must show survives into the digest.
func loadBearingTokens(msgs []llm.Message) []string {
	seen := make(map[string]bool)
	var out []string
	for _, m := range msgs {
		// Tool OUTPUTS are masked (observation masking) and their durable facts live
		// in the memory tier, so they are deliberately NOT part of the in-context
		// scalar guarantee — including them would trigger a repair that un-masks them.
		if isToolObservation(m) {
			continue
		}
		for _, tok := range strings.Fields(m.Content) {
			if llm.IsLoadBearingToken(tok) && !seen[tok] {
				seen[tok] = true
				out = append(out, tok)
			}
		}
	}
	return out
}

// prove checks that every load-bearing token from the source appears as a
// whole-token in the digest. It returns the partitioned (preserved, missing).
//
// Membership is whole-token (strings.Fields on the digest) so that a token like
// "12" is not spuriously "found" inside "120" — the same whole-token discipline
// the marker checks use elsewhere in the codebase.
func prove(loadBearing []string, digest []llm.Message) (preserved, missing []string) {
	present := make(map[string]bool)
	for _, m := range digest {
		for _, tok := range strings.Fields(m.Content) {
			present[tok] = true
		}
	}
	for _, lb := range loadBearing {
		if present[lb] {
			preserved = append(preserved, lb)
		} else {
			missing = append(missing, lb)
		}
	}
	return preserved, missing
}

// repairSpans returns the verbatim SOURCE spans needed to restore every token in
// missing. For each missing token it finds the first source span containing that
// token (whole-token) and includes it once. Re-appending the original span
// verbatim (rather than the bare token) preserves the fact's context, which is
// why the old "keep the number alone" approach was insufficient.
//
// This is the heart of the model-independent guarantee: no matter what the chaff
// summarizer did, the missing wheat is recovered from the SOURCE, not the model.
func repairSpans(missing []string, source []llm.Message) []string {
	if len(missing) == 0 {
		return nil
	}
	missingSet := make(map[string]bool, len(missing))
	for _, m := range missing {
		missingSet[m] = true
	}
	var repairs []string
	added := make(map[string]bool)
	// Walk source spans in order; emit a span as soon as it covers a still-missing
	// token, then mark all of that span's missing tokens covered. Skip tool outputs:
	// they are masked, so repairing from them would un-mask the cleared observation.
	for _, m := range source {
		if isToolObservation(m) {
			continue
		}
		for _, s := range splitSpans(m.Content) {
			toks := strings.Fields(s)
			covers := false
			for _, tok := range toks {
				if missingSet[tok] && !added[tok] {
					covers = true
					break
				}
			}
			if !covers {
				continue
			}
			repairs = append(repairs, s)
			for _, tok := range toks {
				if missingSet[tok] {
					added[tok] = true
				}
			}
		}
	}
	return repairs
}
