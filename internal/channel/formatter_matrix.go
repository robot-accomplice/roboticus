package channel

import (
	"encoding/json"
	"html"
	"regexp"
	"strings"
)

// --- Matrix Formatter ---

// MatrixFormatter converts Markdown to Matrix's HTML-subset format.
// Matrix supports a subset of HTML in formatted_body.
type MatrixFormatter struct{}

func (f *MatrixFormatter) Platform() string { return "matrix" }

// matrixBoldRe matches **text** for bold conversion.
var matrixBoldRe = regexp.MustCompile(`\*\*([^*]+)\*\*`)

// matrixItalicRe matches *text* for italic conversion (after bold is handled).
var matrixItalicRe = regexp.MustCompile(`\*([^*]+)\*`)

// matrixInlineCodeRe matches `code` for inline code conversion.
var matrixInlineCodeRe = regexp.MustCompile("`([^`]+)`")

func (f *MatrixFormatter) Format(content string) string {
	content = preprocess(content)

	var b strings.Builder
	inCode := false
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "```") {
			if inCode {
				b.WriteString("</code></pre>\n")
			} else {
				lang := strings.TrimSpace(strings.TrimPrefix(line, "```"))
				if lang != "" {
					if classAttr, err := json.Marshal("language-" + html.EscapeString(lang)); err == nil {
						b.WriteString("<pre><code class=" + string(classAttr) + ">")
					} else {
						b.WriteString("<pre><code>")
					}
				} else {
					b.WriteString("<pre><code>")
				}
			}
			inCode = !inCode
			continue
		}
		if inCode {
			b.WriteString(line + "\n")
			continue
		}

		// Headers -> HTML.
		if strings.HasPrefix(line, "### ") {
			b.WriteString("<h3>" + strings.TrimPrefix(line, "### ") + "</h3>\n")
			continue
		}
		if strings.HasPrefix(line, "## ") {
			b.WriteString("<h2>" + strings.TrimPrefix(line, "## ") + "</h2>\n")
			continue
		}
		if strings.HasPrefix(line, "# ") {
			b.WriteString("<h1>" + strings.TrimPrefix(line, "# ") + "</h1>\n")
			continue
		}

		// Inline formatting: bold, italic, code, links.
		line = matrixBoldRe.ReplaceAllString(line, "<strong>$1</strong>")
		line = matrixItalicRe.ReplaceAllString(line, "<em>$1</em>")
		line = matrixInlineCodeRe.ReplaceAllString(line, "<code>$1</code>")
		line = mdLinkRe.ReplaceAllString(line, `<a href="$2">$1</a>`)

		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String())
}
