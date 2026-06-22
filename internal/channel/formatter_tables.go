// Code organization: part of package channel, split from formatter.go (~500-line cap).
// Markdown-table detection shared by the per-platform formatters: platforms that
// cannot render Markdown tables (Telegram MarkdownV2, WhatsApp's proportional
// font) wrap a detected table block verbatim in a monospace code block instead.
package channel

import (
	"regexp"
	"strings"
)

// tableSeparatorCellRe matches a single GFM table separator cell: dashes with
// optional alignment colons (e.g. "---", ":--", "--:", ":-:").
var tableSeparatorCellRe = regexp.MustCompile(`^:?-+:?$`)

// isTableSeparator reports whether a line is a GFM table separator row — cells
// of dashes with optional alignment colons, e.g. "|---|:--:|" or "--- | ---".
// It is the anchor that distinguishes a real table from prose containing a pipe.
func isTableSeparator(line string) bool {
	line = strings.TrimSpace(line)
	if !strings.Contains(line, "-") || !strings.Contains(line, "|") {
		return false
	}
	cells := 0
	for _, c := range strings.Split(line, "|") {
		c = strings.TrimSpace(c)
		if c == "" {
			continue // leading/trailing pipe produces empty edge cells
		}
		if !tableSeparatorCellRe.MatchString(c) {
			return false
		}
		cells++
	}
	return cells >= 1
}

// tableBlockEnd returns the exclusive end index of a Markdown table block
// beginning at lines[start] (a row that contains a pipe, immediately followed by
// a separator row, then zero or more data rows), or start if no table begins
// there. Used to wrap tabular data verbatim for platforms that cannot render
// Markdown tables.
func tableBlockEnd(lines []string, start int) int {
	if start+1 >= len(lines) {
		return start
	}
	if !strings.Contains(lines[start], "|") {
		return start
	}
	if !isTableSeparator(lines[start+1]) {
		return start
	}
	end := start + 2
	for end < len(lines) {
		t := strings.TrimSpace(lines[end])
		if t == "" || !strings.Contains(t, "|") {
			break
		}
		end++
	}
	return end
}
