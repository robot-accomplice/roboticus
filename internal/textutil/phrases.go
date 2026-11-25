// Word-boundary phrase matching, centralized.
//
// Classification lists of trigger phrases were matched with plain
// strings.Contains. Unanchored substring matching makes every short common
// word a false positive: "score" fires inside "scored", "read" inside "ready",
// "page" inside "pages of". One such pair misrouted a status-report turn into
// a live-web-evidence turn and cost eight model round trips.
//
// PhraseSet matches the same phrases at word boundaries, with a regular
// English plural suffix allowed so "scores" and "sites" still match while
// "scored" and "sitemap" do not. It matches strictly fewer strings than
// strings.Contains: no phrase is added and no exception list is introduced.
package textutil

import (
	"regexp"
	"strings"
)

// PhraseSet tests whether any of a fixed set of phrases appears in a string as
// a whole word. Build it once at package scope; the compiled pattern is shared.
type PhraseSet struct {
	re *regexp.Regexp
}

// NewPhraseSet compiles phrases into one alternation. Phrases are matched
// case-insensitively and may contain spaces. An empty or all-blank set never
// matches. Phrase text is quoted, so it is literal, not a pattern.
func NewPhraseSet(phrases []string) *PhraseSet {
	quoted := make([]string, 0, len(phrases))
	for _, phrase := range phrases {
		trimmed := strings.TrimSpace(phrase)
		if trimmed == "" {
			continue
		}
		quoted = append(quoted, regexp.QuoteMeta(trimmed))
	}
	if len(quoted) == 0 {
		return &PhraseSet{}
	}
	// (?:e?s)? admits the regular plural and third-person-singular forms of a
	// listed phrase ("scores", "fetches") without admitting a different word
	// that merely starts with it ("scored", "ready").
	return &PhraseSet{re: regexp.MustCompile(`(?i)\b(?:` + strings.Join(quoted, "|") + `)(?:e?s)?\b`)}
}

// MatchesAny reports whether any phrase appears in s as a whole word.
func (p *PhraseSet) MatchesAny(s string) bool {
	if p == nil || p.re == nil {
		return false
	}
	return p.re.MatchString(s)
}
