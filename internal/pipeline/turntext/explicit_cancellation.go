package turntext

import "strings"

// IsExplicitCancellation reports whether a short follow-up is a clear
// cancellation or redirection speech act against the pending action, as opposed
// to a continuation that merely contains a lexicon word. Precision matters: a
// cancellation marker must GOVERN the utterance (it is the whole message, or it
// targets a referential object pointing back at the pending action), so
// "stop at the third file" — which begins with "stop" but then refines HOW to
// run the pending action — is correctly NOT a cancellation. An explicit "do X
// instead" redirection also cancels the pending action and is treated as such.
//
// Reuses the IsClearlyNegativeContinuation lexicon as the cancellation
// vocabulary rather than duplicating it.
func IsExplicitCancellation(content string) bool {
	lower := strings.Trim(strings.TrimSpace(strings.ToLower(content)), " \t\r\n.!;:,")
	if lower == "" || len(strings.Fields(lower)) > 8 {
		return false
	}
	// Bare cancellation: "stop", "cancel", "never mind", "don't", "no" alone.
	if IsClearlyNegativeContinuation(lower) && !hasTrailingActionObject(lower) {
		return true
	}
	// Referential cancellation: a negative marker followed by a pronoun that
	// points back at the pending action ("cancel that", "don't do that",
	// "forget it"). The referential object confirms the target is the prior
	// proposal, not a new in-task constraint.
	for _, phrase := range []string{
		"cancel that", "cancel this", "cancel it",
		"stop that", "stop this", "stop it",
		"don't do that", "do not do that", "don't do this", "do not do this",
		"forget it", "forget that", "scrap that", "scratch that",
	} {
		if lower == phrase || strings.HasPrefix(lower, phrase+" ") {
			return true
		}
	}
	// Explicit redirection: "do X instead" cancels the pending action in favor of
	// a new directive.
	if strings.HasSuffix(lower, " instead") || strings.Contains(lower, " instead of ") {
		return true
	}
	return false
}

// hasTrailingActionObject reports whether a bare-marker message continues into
// an in-task directive ("stop at the third file") rather than ending at the
// cancellation marker ("stop"). Such a message refines the pending action and
// must not be read as a cancellation.
func hasTrailingActionObject(lower string) bool {
	for _, marker := range []string{"stop", "cancel"} {
		if rest, ok := strings.CutPrefix(lower, marker+" "); ok {
			return strings.TrimSpace(rest) != ""
		}
	}
	return false
}
