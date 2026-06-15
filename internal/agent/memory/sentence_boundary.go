package memory

import "strings"

// titleAbbreviations are honorifics/titles whose trailing period is not a
// sentence terminator. Kept lowercase; the match is case-insensitive.
var titleAbbreviations = map[string]bool{
	"dr": true, "mr": true, "mrs": true, "ms": true, "prof": true,
	"sr": true, "jr": true, "st": true, "rev": true, "hon": true,
	"gen": true, "col": true, "lt": true, "sgt": true, "capt": true,
}

// endsWithTitleAbbreviation reports whether text (the content up to but not
// including a '.') ends with a known title abbreviation, so first-sentence
// extraction does not split "Dr. Priya" into the fragment "Dr." — the
// memory-grounding confabulation RCA where "...is Dr. Priya Venkataraman" was
// stored as "...is Dr." and recall surfaced an uncompletable fragment.
func endsWithTitleAbbreviation(text string) bool {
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
