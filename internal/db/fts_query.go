package db

import "strings"

// WHY. SanitizeFTSQuery makes every word of a question a required term, so a natural question
// finds a row only when the row holds every word, including "where", "are" and "we" (finding F10
// of the dreaming plan). AnyTermFTSQuery is candidate C2 of the memory search bake-off
// (docs/decisions/2026-12-09-memory-search.md): it drops function words, matches any remaining
// term, and matches each term as a prefix. The caller ranks by bm25, so rows that hold more of the
// rarer terms come first. memory_fts already stems with the porter tokenizer (migration 069).

// ftsStopWords are English function words and question words. They carry no topic, and as OR
// terms they would match most rows.
var ftsStopWords = func() map[string]struct{} {
	words := strings.Fields(`a about after all also am an and any are as at be been before being
		but by can could did do does doing done for from had has have having he her here hers him his
		how i if in into is it its just me my myself no not now of on or our ours out over she should
		so some than that the their them then there these they this those to too up us very was we
		were what when where which while who whom why will with would yet you your yours`)
	m := make(map[string]struct{}, len(words))
	for _, w := range words {
		m[w] = struct{}{}
	}
	return m
}()

// ftsMinTermLen drops one-character terms: as prefixes they match almost every row.
const ftsMinTermLen = 2

// ContentTerms returns the content words of a question, lowercased and in order: function words,
// one-character words and repeats are dropped, and FTS syntax characters are removed. Every
// keyword match over memory uses it, so all of them agree on what a question is about.
func ContentTerms(query string) []string {
	cleaned := strings.NewReplacer("*", " ", "\"", " ", "(", " ", ")", " ").Replace(query)
	seen := map[string]struct{}{}
	var terms []string
	for _, f := range strings.Fields(cleaned) {
		w := strings.ToLower(strings.Trim(f, ".,;:!?'’`"))
		if len([]rune(w)) < ftsMinTermLen {
			continue
		}
		if _, stop := ftsStopWords[w]; stop {
			continue
		}
		if _, dup := seen[w]; dup {
			continue
		}
		seen[w] = struct{}{}
		terms = append(terms, w)
	}
	return terms
}

// AnyTermFTSQuery builds an FTS5 query that matches a row holding any content term of the
// question in its content column, each term as a quoted prefix. It returns "" when the question
// has no content term.
func AnyTermFTSQuery(query string) string {
	var terms []string
	for _, w := range ContentTerms(query) {
		terms = append(terms, "\""+w+"\"*")
	}
	if len(terms) == 0 {
		return ""
	}
	// Only the content column: memory_fts also indexes category, source_table and source_id, and a
	// term such as "memory" would match every row through source_table.
	return "content : (" + strings.Join(terms, " OR ") + ")"
}
