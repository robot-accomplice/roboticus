package cmdutil

import (
	"bufio"
	"fmt"
	"io"
	"strings"

	"roboticus/internal/core"
)

// print.go is the shared CLI design-language vocabulary: one set of themed
// status printers (section rule + status glyphs) so every command renders the
// same way instead of each reimplementing it. Whitespace is part of the
// language — sections get a blank line before and after and a 2-space indent on
// the rule, matching the mechanic surface.
//
// Trailing whitespace is part of the language too: every command leaves exactly
// one trailing newline before returning to the shell prompt. That rule is
// enforced once, systemically, in rootCmd.PersistentPostRun (cmd/root.go) — not
// here — so individual printers must NOT add their own trailing blank line.

// PrintSection prints a "▌ Title" heading with the canonical whitespace.
func PrintSection(title string) {
	fmt.Printf("\n  %s\n\n", CLITheme().CLISectionTitle(title))
}

// Confirm renders a yes/no prompt in the design-language style — a blank line, a
// 2-space indent, the question, and a [y/N] (default no) or [Y/n] (defaultYes)
// suffix — reads one line from in, prints a trailing blank line, and returns the
// decision. Centralizing it stops confirm prompts drifting per call site (some
// indented + blank-spaced, some flush-left). The trailing blank line here is a
// MID-command separator before the next step, distinct from the systemic
// end-of-command newline enforced in PersistentPostRun. An empty answer takes the
// default; any answer beginning with "y" (case-insensitive) is yes.
func Confirm(in io.Reader, out io.Writer, question string, defaultYes bool) bool {
	suffix := "[y/N]"
	if defaultYes {
		suffix = "[Y/n]"
	}
	// Write errors on the prompt are unrecoverable here (the function returns a
	// decision, not an error) and ignored like the other printers above.
	_, _ = fmt.Fprintf(out, "\n  %s %s ", question, suffix)
	line, _ := bufio.NewReader(in).ReadString('\n')
	_, _ = fmt.Fprintln(out)
	ans := strings.ToLower(strings.TrimSpace(line))
	if ans == "" {
		return defaultYes
	}
	return strings.HasPrefix(ans, "y")
}

// PrintStep marks an in-progress action with the action arrow (→).
func PrintStep(format string, a ...any) {
	t := CLITheme()
	fmt.Printf("  %s%s\n", t.IconAction(), fmt.Sprintf(format, a...))
}

// PrintOK marks a successful outcome with the success glyph (✓) + success color.
func PrintOK(format string, a ...any) {
	t := CLITheme()
	fmt.Printf("  %s%s\n", t.IconOk(), t.CLISuccess(fmt.Sprintf(format, a...)))
}

// PrintNote marks a muted, secondary line with a bullet (•) — e.g. "already
// running, nothing to do".
func PrintNote(format string, a ...any) {
	t := CLITheme()
	fmt.Printf("  %s %s\n", core.CLIBullet, t.CLIMuted(fmt.Sprintf(format, a...)))
}

// PrintWarn marks a non-fatal warning with the warn glyph (⚠).
func PrintWarn(format string, a ...any) {
	t := CLITheme()
	fmt.Printf("  %s%s\n", t.IconWarn(), t.CLIWarn(fmt.Sprintf(format, a...)))
}
