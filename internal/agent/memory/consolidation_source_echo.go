package memory

import (
	"regexp"
	"strings"
)

// echoWordPattern is a word for the echo match: letters and digits only, so "madeira+levada",
// "madeira%20levada" and "madeira levada" all give the same words.
var echoWordPattern = regexp.MustCompile(`[\pL\pN]+`)

// withoutRequestEcho returns text with each run of at least minWords consecutive words of the
// principal's request, in the request's order, replaced by spaces. Such a run is the page
// repeating the request: a search page shows its query in the search box, in its address
// ("q=madeira+levada+dragon") and as "results for ...".
//
// WHY (docs/design/dreaming-f6-sources.md, 2026-12-16 store copy): factsOfTheText keeps a fact
// whose words are in the text. On search pages the query words are in the text only as that
// echo, so 7 of 30 hand-labelled kept facts still came from the request. With the echo removed,
// such a fact's words are in the request and not in the text, and factsOfTheText drops it. A fact
// the page states in its own sentences keeps its words: one request word alone, or request words
// in another order, is not an echo.
func withoutRequestEcho(text, request string, minWords int) string {
	if minWords <= 0 || text == "" || request == "" {
		return text
	}
	req := echoWordPattern.FindAllString(strings.ToLower(request), -1)
	if len(req) < minWords {
		return text
	}
	// Lower-casing can change a rune's byte length, so spans come from the lower-case copy and
	// the result is built from it too. factsOfTheText compares in lower case, so nothing is lost.
	lower := strings.ToLower(strings.ReplaceAll(text, "%20", " "))
	spans := echoWordPattern.FindAllStringIndex(lower, -1)
	out := []byte(lower)
	for i := 0; i < len(spans); {
		n := longestRequestRun(lower, spans[i:], req)
		if n < minWords {
			i++
			continue
		}
		for b := spans[i][0]; b < spans[i+n-1][1]; b++ {
			out[b] = ' '
		}
		i += n
	}
	return string(out)
}

// longestRequestRun returns the length of the longest run of text words, starting at spans[0],
// that equals consecutive words of req.
func longestRequestRun(text string, spans [][]int, req []string) int {
	best := 0
	first := text[spans[0][0]:spans[0][1]]
	for k, w := range req {
		if w != first {
			continue
		}
		n := 1
		for n < len(spans) && k+n < len(req) && text[spans[n][0]:spans[n][1]] == req[k+n] {
			n++
		}
		best = max(best, n)
	}
	return best
}
