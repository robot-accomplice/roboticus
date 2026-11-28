package textutil

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// HTMLToText reduces an HTML document to its readable text, and reports whether s was HTML at all.
//
// WHY A PARSER AND NOT A PATTERN: the markup a page carries is the bulk of what it costs. A measured
// news page spent 131k tokens of context and memory on a DOCTYPE, meta tags and class attributes,
// with the headlines far below (KOP-177 (#425)). Regular expressions over markup miss the cases that
// matter -- unterminated comments, `<` inside scripts, entities that re-form into tags -- so each one
// got its own pattern and the next case walked past them. The HTML5 tokenizer has one definition of
// all of those.
//
// isHTML is a STRUCTURAL signal: true when the tokenizer found at least one element tag, doctype or
// comment. Plain text that merely mentions a word like "html" is not HTML; text that carries a tag is.
// When isHTML is false the input is returned unchanged, so a caller can apply this to any tool output
// without damaging text that was never markup.
//
// Script, style, template and noscript content is dropped: it is code, not reading. Block elements
// end a line, so headings and paragraphs stay separate; runs of whitespace collapse to one space.
// Line breaks inside <pre> are kept; elsewhere a source line break is whitespace, as a browser shows it.
func HTMLToText(s string) (text string, isHTML bool) {
	z := html.NewTokenizer(strings.NewReader(s))
	var b strings.Builder
	skipDepth, preDepth := 0, 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			if !isHTML {
				return s, false
			}
			return collapseLines(b.String()), true
		case html.DoctypeToken, html.CommentToken:
			isHTML = true
		case html.StartTagToken, html.SelfClosingTagToken:
			isHTML = true
			name, _ := z.TagName()
			a := atom.Lookup(name)
			if nonReadingElements[a] {
				skipDepth++
			}
			if a == atom.Pre {
				preDepth++
			}
			if blockElements[a] {
				b.WriteByte('\n')
			}
		case html.EndTagToken:
			isHTML = true
			name, _ := z.TagName()
			a := atom.Lookup(name)
			if nonReadingElements[a] && skipDepth > 0 {
				skipDepth--
			}
			if a == atom.Pre && preDepth > 0 {
				preDepth--
			}
			if blockElements[a] {
				b.WriteByte('\n')
			}
		case html.TextToken:
			if skipDepth > 0 {
				break
			}
			if preDepth > 0 {
				b.Write(z.Text())
			} else {
				// Outside <pre>, a source line break inside text is only whitespace; block elements make lines.
				b.WriteString(strings.ReplaceAll(string(z.Text()), "\n", " "))
			}
		}
	}
}

// nonReadingElements hold code or alternate content, never text a reader sees.
var nonReadingElements = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Template: true, atom.Noscript: true,
}

// blockElements end a line of text, so separate headlines and paragraphs do not run together.
var blockElements = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Br: true, atom.Li: true, atom.Tr: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Section: true, atom.Article: true, atom.Header: true, atom.Footer: true,
	atom.Title: true, atom.Table: true, atom.Ul: true, atom.Ol: true, atom.Blockquote: true,
	atom.Pre: true, atom.Hr: true,
}

// collapseLines collapses whitespace inside each line and drops empty lines.
func collapseLines(s string) string {
	lines := strings.Split(s, "\n")
	out := lines[:0]
	for _, line := range lines {
		if f := strings.Fields(line); len(f) > 0 {
			out = append(out, strings.Join(f, " "))
		}
	}
	return strings.Join(out, "\n")
}
