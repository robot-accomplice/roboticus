package textutil

import (
	"strings"
	"testing"
)

// A fetched page must reach the model as its reading text. Markup, scripts and styles are the bulk of
// a page's bytes and carry nothing a reader sees (KOP-177: a news page cost 131k tokens of markup).
func TestHTMLToText_KeepsReadingTextDropsMarkup(t *testing.T) {
	page := `<!DOCTYPE html><html><head><title>Daily News</title>
<meta name="viewport" content="width=device-width">
<style>.headline { color: red; }</style>
<script>var tracker = "<h1>not a heading</h1>";</script></head>
<body><div class="nav-wrapper-outer"><h1>Headline One</h1>
<p>First   paragraph
 text.</p><noscript>Enable JavaScript</noscript><h2>Headline Two</h2><p>Second paragraph.</p></div></body></html>`

	got, isHTML := HTMLToText(page)
	if !isHTML {
		t.Fatal("isHTML = false for a full HTML document")
	}
	want := "Daily News\nHeadline One\nFirst paragraph text.\nHeadline Two\nSecond paragraph."
	if got != want {
		t.Fatalf("HTMLToText:\n got %q\nwant %q", got, want)
	}
	for _, leaked := range []string{"tracker", "color: red", "viewport", "nav-wrapper", "Enable JavaScript", "not a heading"} {
		if strings.Contains(got, leaked) {
			t.Errorf("output kept non-reading content %q", leaked)
		}
	}
}

// Plain tool output must pass through unchanged, so a caller can apply HTMLToText to any output
// without damaging text that was never markup. Mentioning the word "html" does not make text HTML:
// the signal is structural (a tag, doctype or comment), never a word match.
func TestHTMLToText_PlainTextIsUnchanged(t *testing.T) {
	for _, plain := range []string{
		"",
		"exit status 0\n  two  spaces kept\n",
		"The page is html and uses the body element; 3 < 4 and 5 > 2.",
		`{"html": "no tags here"}`,
	} {
		got, isHTML := HTMLToText(plain)
		if isHTML {
			t.Errorf("isHTML = true for plain text %q", plain)
		}
		if got != plain {
			t.Errorf("plain text changed: got %q want %q", got, plain)
		}
	}
}

// A fragment with one tag is HTML: its text is extracted and the tag removed.
func TestHTMLToText_FragmentIsHTML(t *testing.T) {
	got, isHTML := HTMLToText("Price: <b>42</b> &amp; rising")
	if !isHTML || got != "Price: 42 & rising" {
		t.Fatalf("got (%q, %v), want (%q, true)", got, isHTML, "Price: 42 & rising")
	}
}

// Preformatted text keeps its lines (code, tables of figures); elsewhere a browser shows a source line
// break as a space, so the text must too.
func TestHTMLToText_PreKeepsLines(t *testing.T) {
	got, _ := HTMLToText("<p>one\ntwo</p><pre>line a\nline b</pre>")
	if want := "one two\nline a\nline b"; got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
