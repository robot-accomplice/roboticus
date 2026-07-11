package admin

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/mechanic"
)

// mechanicProposalIndent indents a proposal detail line under its domain row.
const mechanicProposalIndent = "    "

// printMechanicProposal prints one proposed action as an indented, WRAPPED detail
// block. A proposal's summary plus its reversal note is often long (a dead-provider
// config path plus an explanation); the CLI design language requires long text to wrap
// within a detail column rather than run edge-to-edge off the terminal. Every wrapped
// line carries the same indent, so continuation lines stay aligned. It is muted
// (secondary detail under the actionable "needs_manual_action" row), never error-red:
// a proposal is an action the operator may take, not a failure.
func printMechanicProposal(a mechanic.Action) {
	printMechanicProposalTo(os.Stdout, a)
}

// printMechanicProposalTo is the writer-injectable core of printMechanicProposal,
// separated so the wrap/indent contract is unit-testable against a buffer.
func printMechanicProposalTo(w io.Writer, a mechanic.Action) {
	theme := mechanicCLITheme()
	text := strings.TrimSpace(a.Summary)
	if reversal := strings.TrimSpace(a.Reversal); reversal != "" {
		text += " (" + reversal + ")"
	}
	width := mechanicProposalWrapWidth() - len(mechanicProposalIndent)
	for _, line := range core.CLIWrapField(text, width) {
		_, _ = fmt.Fprintf(w, "%s%s\n", mechanicProposalIndent, theme.CLIMuted(line))
	}
	// A manual finding the mechanic will not perform carries exact operator steps.
	// Render them on their own indented, wrapped "To fix:" line so no finding
	// dead-ends without telling the operator precisely how to act.
	if rem := strings.TrimSpace(a.Remediation); rem != "" {
		for i, line := range core.CLIWrapField("To fix: "+rem, width) {
			prefix := mechanicProposalIndent
			if i > 0 {
				prefix += "        " // align continuation under the text after "To fix: "
			}
			_, _ = fmt.Fprintf(w, "%s%s\n", prefix, theme.CLIMuted(line))
		}
	}
}

// printMechanicNote prints one muted, indented note line under a domain row (for
// example the collapsed "+ N more accepted" summary of an all/none decision). It
// reuses the proposal indent so the note aligns with the proposals above it.
func printMechanicNote(text string) {
	theme := mechanicCLITheme()
	fmt.Printf("%s%s\n", mechanicProposalIndent, theme.CLIMuted(strings.TrimSpace(text)))
}

// mechanicProposalWrapWidth resolves the column width for wrapped proposal detail. It
// honors COLUMNS when set (so a piped or explicitly-sized terminal wraps to fit), else
// a readable fixed default so a long proposal wraps instead of overflowing. A floor
// keeps a very narrow COLUMNS from wrapping every word.
func mechanicProposalWrapWidth() int {
	if raw := strings.TrimSpace(os.Getenv("COLUMNS")); raw != "" {
		if cols, err := strconv.Atoi(raw); err == nil && cols >= 40 {
			return cols
		}
	}
	return mechanicDefaultOutputWidth
}
