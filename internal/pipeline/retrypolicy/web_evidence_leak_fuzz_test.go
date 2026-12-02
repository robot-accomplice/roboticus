package retrypolicy

import (
	"kopos/internal/pipeline/turntext"
	"testing"
)

// FuzzWebEvidenceSummaryLineNeverLeaksMarkup guards the recurring web-evidence
// hygiene class: firstWebEvidenceSummaryLine reduces a web-read tool output to a
// single user-facing evidence line and must never surface raw HTML markup
// (doctype, tags, or comments). Each instance of this leak was fixed one input
// at a time this cycle (a97ef57a, d42d69bc); this soak guards the property over
// arbitrary outputs so the next variant cannot regress silently.
//
// Property: whatever the tool output, the surfaced line contains no HTML markup.
func FuzzWebEvidenceSummaryLineNeverLeaksMarkup(f *testing.F) {
	for _, seed := range []string{
		"Source URL: https://x/y\n<!DOCTYPE html><html><body>Hello world</body></html>",
		"<!-- For non-Retina displays -->\nThe forecast for Springfield is 18C and sunny.",
		"foo bar <!-- unterminated comment with no close", // exercises residual-markup path
		"<!doctype", // bare doctype, no closing >
		"Title: Homepage\n<p>Partly cloudy, high of 21°C</p>",
		"Screenshot of viewport\n<img src=\"x.png\"/>",
		`{"ethereum":{"usd":2001.86}}`,
		"Page Title: Weather\n<div class=\"temp\">Rain expected this afternoon</div>",
		"plain readable evidence with no markup at all",
		"HTTP 200 OK\nContent-Security-Policy: default-src 'self'\n<span>Clear skies</span>",
	} {
		f.Add(seed)
	}

	f.Fuzz(func(t *testing.T, output string) {
		line := firstWebEvidenceSummaryLine(output)
		if line == "" {
			return // nothing surfaced — no leak possible
		}
		if turntext.ContainsHTMLMarkup(line) {
			t.Fatalf("surfaced web-evidence line leaked HTML markup: %q\nfrom output: %q", line, output)
		}
	})
}
