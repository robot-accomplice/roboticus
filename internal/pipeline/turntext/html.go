package turntext

import (
	"regexp"
	"strings"
)

var htmlMarkupRE = regexp.MustCompile(`(?is)<!--|<!doctype|</?[a-z][a-z0-9]*(\s[^>]*)?>`)

// ContainsHTMLMarkup reports whether s carries HTML tags, a doctype, or an HTML
// comment that must never be surfaced verbatim as user-facing evidence; the
// caller reduces such content to readable text via StripHTML.
func ContainsHTMLMarkup(s string) bool {
	return htmlMarkupRE.MatchString(s)
}

// StripHTML reduces HTML to readable text: it decodes entities, drops comments, scripts, styles
// and doctypes, removes tags and collapses whitespace.
func StripHTML(text string) string {
	text = strings.NewReplacer("\n", " ", "\r", " ", "\t", " ").Replace(text)
	// Decode entities first so escaped markup (&lt;script&gt;) is neutralized by
	// the strips below instead of re-forming into live markup after them.
	text = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">", "&#39;", "'", "&quot;", `"`).Replace(text)
	// Comments and doctype declarations may arrive unterminated (no closing -->
	// or >), so match through the closing delimiter OR end of string; otherwise a
	// bare "<!--" or "<!doctype" opener survives and leaks as user-facing markup.
	text = regexp.MustCompile(`(?is)<!--.*?(?:-->|$)`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?is)<!doctype[^>]*>?`).ReplaceAllString(text, " ")
	text = regexp.MustCompile(`(?s)<[^>]+>`).ReplaceAllString(text, " ")
	return strings.Join(strings.Fields(text), " ")
}
