// Code organization: part of package core, split from style.go (~500-line cap).
package core

import (
	"fmt"
	"strings"
)

// CLIAccent applies the shared CLI accent color for section identity and
// operator focus. It should not be used as the only carrier of meaning.
func (t *Theme) CLIAccent(text string) string {
	return t.Colorize(t.Info(), text)
}

// CLIMuted applies the shared CLI muted style for labels, separators, and
// secondary metadata.
func (t *Theme) CLIMuted(text string) string {
	return t.Colorize(t.Dim(), text)
}

// CLIGray returns a neutral gray escape code for secondary icons. Unlike
// CLIMuted, this stays theme-neutral so icons read as instrumentation marks
// rather than body text.
func (t *Theme) CLIGray() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[90m"
}

// CLIGrayText applies neutral gray to icon-sized glyphs.
func (t *Theme) CLIGrayText(text string) string {
	return t.Colorize(t.CLIGray(), text)
}

// CLISectionTitle renders a shared human-facing CLI section heading. Commands
// may still apply their own indentation, but the marker and accent treatment
// stay centralized so CLI output has one visual grammar.
func (t *Theme) CLISectionTitle(title string) string {
	return t.CLIAccent(CLISectionPrefix + strings.TrimSpace(title))
}

// CLIFieldLabel renders a padded field label for key/value blocks. Padding uses
// visible width so embedded semantic colors do not throw off column alignment.
func (t *Theme) CLIFieldLabel(label string, width int) string {
	if width <= 0 {
		return t.CLIMuted(label)
	}
	if CLIStripANSI(label) == label {
		return t.CLIMuted(cliPadVisible(label, width, CLIAlignLeft))
	}
	return cliPadVisible(label, width, CLIAlignLeft)
}

// CLISectionLine renders a complete section heading line with the shared
// Roboticus section marker and caller-supplied indentation.
func (t *Theme) CLISectionLine(indent, title string) string {
	return indent + t.CLISectionTitle(title)
}

// CLIFieldLine renders a complete aligned field line with caller-supplied
// indentation. Labels are padded before colorization so visible widths remain
// stable in colored and uncolored output.
func (t *Theme) CLIFieldLine(indent, label, value string, width int) string {
	return fmt.Sprintf("%s%s %s", indent, t.CLIFieldLabel(label, width), value)
}

// CLIRule renders a muted horizontal rule for compact CLI tables.
func (t *Theme) CLIRule(width int) string {
	if width <= 0 {
		return ""
	}
	return t.CLIMuted(strings.Repeat(CLIRuleChar, width))
}

// CLISuccess applies the shared CLI success color.
func (t *Theme) CLISuccess(text string) string {
	return t.Colorize(t.Success(), text)
}

// CLIError applies the shared CLI error color.
func (t *Theme) CLIError(text string) string {
	return t.Colorize(t.Error(), text)
}

// CLIWarn applies the shared CLI warning color.
func (t *Theme) CLIWarn(text string) string {
	return t.Colorize(t.Warn(), text)
}

// CLIGradeColor returns the red-to-green qualitative grade gradient.
func (t *Theme) CLIGradeColor(grade string) string {
	if !t.enabled {
		return ""
	}
	switch strings.ToUpper(strings.TrimSpace(grade)) {
	case "A":
		return "\x1b[38;5;46m"
	case "A-":
		return "\x1b[38;5;40m"
	case "B":
		return "\x1b[38;5;154m"
	case "B-":
		return "\x1b[38;5;112m"
	case "C":
		return "\x1b[38;5;226m"
	case "C-":
		return "\x1b[38;5;220m"
	case "D":
		return "\x1b[38;5;208m"
	case "D-":
		return "\x1b[38;5;202m"
	case "F":
		return "\x1b[38;5;196m"
	default:
		return ""
	}
}

// CLIGrade applies the shared qualitative grade gradient.
func (t *Theme) CLIGrade(grade string) string {
	return t.Colorize(t.CLIGradeColor(grade), grade)
}

// CLIVisibleWidth returns the printable width of a string after stripping ANSI
// escape sequences. Roboticus CLI layout code should use this instead of
// len(...) whenever colored strings participate in column calculations.
func CLIVisibleWidth(content string) int {
	return len([]rune(CLIStripANSI(content)))
}

// CLIStripANSI removes simple CSI color/control sequences from human-facing
// strings before width calculations, previews, or non-colored comparisons.
func CLIStripANSI(content string) string {
	var b strings.Builder
	for i := 0; i < len(content); i++ {
		// Variation selectors U+FE0E (text) / U+FE0F (emoji) are zero-width; drop them
		// so a text-presentation glyph like "⚠︎" measures as one visible cell in
		// column math (UTF-8: EF B8 8E / EF B8 8F).
		if i+2 < len(content) && content[i] == 0xEF && content[i+1] == 0xB8 && (content[i+2] == 0x8E || content[i+2] == 0x8F) {
			i += 2
			continue
		}
		if content[i] != 0x1b {
			b.WriteByte(content[i])
			continue
		}
		if i+1 < len(content) && content[i+1] == '[' {
			i += 2
			for i < len(content) {
				c := content[i]
				if c >= 0x40 && c <= 0x7e {
					break
				}
				i++
			}
		}
	}
	return b.String()
}

// CLIWrapField wraps content for a fixed-width detail column. It keeps wrapping
// ANSI-safe for ordinary colored labels by measuring visible width, while still
// splitting long uncolored tokens that would otherwise break the column.
func CLIWrapField(content string, width int) []string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}
	if width <= 0 {
		return []string{content}
	}
	words := strings.Fields(content)
	if len(words) == 0 {
		return nil
	}
	lines := make([]string, 0, len(words))
	var current strings.Builder
	currentWidth := 0
	for _, word := range words {
		wordWidth := CLIVisibleWidth(word)
		if !strings.Contains(word, "\x1b") && wordWidth > width {
			if current.Len() > 0 {
				lines = append(lines, current.String())
				current.Reset()
				currentWidth = 0
			}
			lines = append(lines, cliWrapLongWord(word, width)...)
			continue
		}
		if current.Len() == 0 {
			current.WriteString(word)
			currentWidth = wordWidth
			continue
		}
		if currentWidth+1+wordWidth <= width {
			current.WriteByte(' ')
			current.WriteString(word)
			currentWidth += 1 + wordWidth
			continue
		}
		lines = append(lines, current.String())
		current.Reset()
		current.WriteString(word)
		currentWidth = wordWidth
	}
	if current.Len() > 0 {
		lines = append(lines, current.String())
	}
	return lines
}

func cliWrapLongWord(word string, width int) []string {
	if width <= 0 {
		return []string{word}
	}
	runes := []rune(word)
	lines := make([]string, 0, (len(runes)/width)+1)
	for len(runes) > width {
		lines = append(lines, string(runes[:width]))
		runes = runes[width:]
	}
	if len(runes) > 0 {
		lines = append(lines, string(runes))
	}
	return lines
}

// CLIRoleLabel renders model-emitted chat roles as operator-facing labels.
func (t *Theme) CLIRoleLabel(role string) string {
	role = strings.ToLower(strings.TrimSpace(role))
	if role == "" {
		return ""
	}
	return t.Colorize(t.Bold()+t.Info(), role+": ")
}

// CLITable renders a compact table with headers and a shared muted separator.
// It intentionally stays small: command packages own domain rows and column
// choices; the theme owns width, alignment, color, and separator rules.
func (t *Theme) CLITable(indent string, columns []CLITableColumn, rows [][]string) string {
	if len(columns) == 0 {
		return ""
	}
	widths := make([]int, len(columns))
	for i, column := range columns {
		widths[i] = CLIVisibleWidth(column.Header)
	}
	for _, row := range rows {
		for i := range columns {
			if i >= len(row) {
				continue
			}
			if width := CLIVisibleWidth(row[i]); width > widths[i] {
				widths[i] = width
			}
		}
	}
	var b strings.Builder
	writeRow := func(cells []string, header bool) {
		b.WriteString(indent)
		for i, column := range columns {
			if i > 0 {
				b.WriteString("  ")
			}
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			cell = cliPadVisible(cell, widths[i], column.Align)
			if header {
				cell = t.CLIMuted(cell)
			}
			b.WriteString(cell)
		}
		b.WriteByte('\n')
	}
	headers := make([]string, len(columns))
	for i, column := range columns {
		headers[i] = column.Header
	}
	writeRow(headers, true)
	ruleWidth := 0
	for i, width := range widths {
		if i > 0 {
			ruleWidth += 2
		}
		ruleWidth += width
	}
	b.WriteString(indent)
	b.WriteString(t.CLIRule(ruleWidth))
	b.WriteByte('\n')
	for _, row := range rows {
		writeRow(row, false)
	}
	return strings.TrimRight(b.String(), "\n")
}

func cliPadVisible(content string, width int, align CLIAlign) string {
	padding := width - CLIVisibleWidth(content)
	if padding <= 0 {
		return content
	}
	if align == CLIAlignRight {
		return strings.Repeat(" ", padding) + content
	}
	return content + strings.Repeat(" ", padding)
}
