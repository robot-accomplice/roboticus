package textutil

import "strings"

// titleAbbreviations are honorifics/titles whose trailing period is not a sentence terminator.
// Kept lowercase; the match is case-insensitive.
var titleAbbreviations = map[string]bool{
	"dr": true, "mr": true, "mrs": true, "ms": true, "prof": true,
	"sr": true, "jr": true, "st": true, "rev": true, "hon": true,
	"gen": true, "col": true, "lt": true, "sgt": true, "capt": true,
}

// EndsWithTitleAbbreviation reports whether text (the content up to but not including a '.') ends
// with a known title abbreviation, so a split does not cut "Dr. Priya" into the fragment "Dr." (the
// memory-grounding RCA where "...is Dr. Priya Venkataraman" was stored as "...is Dr.").
func EndsWithTitleAbbreviation(text string) bool {
	start := len(text)
	for start > 0 {
		c := text[start-1]
		if c == ' ' || c == '\t' || c == '\n' || c == '(' || c == '"' || c == '\'' {
			break
		}
		start--
	}
	return titleAbbreviations[strings.ToLower(text[start:])]
}

// Sentences splits text into trimmed sentences. A sentence ends at '.', '!' or '?' followed by
// white space or the end of the text, except after a title abbreviation, and at every line break,
// so a list item or a heading of a model reply is its own unit. Empty units are dropped.
func Sentences(text string) []string {
	var out []string
	start := 0
	emit := func(end int) {
		if s := strings.TrimSpace(text[start:end]); s != "" {
			out = append(out, s)
		}
		start = end
	}
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case c == '\n':
			emit(i + 1)
		case c == '.' || c == '!' || c == '?':
			atBoundary := i+1 == len(text) || text[i+1] == ' ' || text[i+1] == '\t' || text[i+1] == '\n'
			if atBoundary && !(c == '.' && EndsWithTitleAbbreviation(text[start:i])) {
				emit(i + 1)
			}
		}
	}
	emit(len(text))
	return out
}
