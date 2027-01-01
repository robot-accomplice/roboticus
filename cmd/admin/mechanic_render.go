package admin

import (
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/spf13/viper"

	"roboticus/internal/core"
	buildversion "roboticus/internal/version"
)

func printMechanicBanner(repair bool) {
	theme := mechanicCLITheme()
	fmt.Println()
	printMechanicBannerArt(theme)
	fmt.Printf("  %s\n", theme.CLIMuted("v"+buildversion.Version))
	if repair {
		fmt.Printf("  %s\n", theme.CLIMuted("Performing health checks and repairs..."))
	}
	fmt.Println()
}

func printMechanicBannerArt(theme *core.Theme) {
	accent, reset := theme.Accent(), theme.Reset()
	for _, line := range strings.Split(mechanicBannerArt, "\n") {
		if line == "" {
			fmt.Println()
			continue
		}
		fmt.Println(accent + line + reset)
	}
}

func printMechanicSection(title string) {
	fmt.Printf("\n  %s\n\n", mechanicCLITheme().CLISectionTitle(title))
}

func printMechanicAction(action mechanicRepairAction) {
	fmt.Print("  ")
	printMechanicActionBodyTo(os.Stdout, action)
}

// printMechanicActionBodyTo writes the resolved step body — icon, padded name,
// status text, detail, and any suggested command — to w. It does NOT emit the
// two-space line indent; callers print that themselves (printMechanicAction
// directly, mechanicStepTo before the spinner) so the spinner can occupy the
// icon column while the step runs and the resolved icon overwrites it on stop.
func printMechanicActionBodyTo(w io.Writer, action mechanicRepairAction) {
	status := mechanicDisplayStatus(action.Status, action.Detail)
	theme := mechanicCLITheme()
	icon := mechanicStatusIcon(status)
	name := theme.CLIFieldLabel(mechanicActionDisplayName(action.Name), mechanicActionNameWidth)
	// Pad the status word to a fixed column width so the detail column aligns across
	// rows (status is plain ASCII, so len is its visible width); the colored status
	// keeps its severity color and the trailing pad is uncolored spaces.
	statusPad := mechanicStatusColWidth - len(status)
	if statusPad < 0 {
		statusPad = 0
	}
	value := mechanicStatusText(status) + strings.Repeat(" ", statusPad) + " " + action.Detail
	_, _ = fmt.Fprintf(w, "%s%s %s\n", icon, name, value)
	if action.SuggestedCommand != "" {
		_, _ = fmt.Fprintln(w, theme.CLIFieldLine("    ", "Suggested", action.SuggestedCommand, 12))
	}
}

// mechanicStep renders one work-bearing mechanic step under a braille spinner so
// the operator sees activity instead of a frozen-looking terminal during slow
// operations (COUNT on large tables, PRAGMA integrity_check, VACUUM). It prints
// the line indent, spins in the icon column while work runs, stops the spinner
// (which erases its frame), then prints the resolved body — so the final line is
// identical to printMechanicAction. work is always invoked (even under --json,
// where its side effects populate the report map); the spinner is a no-op on
// non-TTY writers, so piped/CI/--json capture stays clean. See spinner.go for
// the v1.0.6 platform rule this satisfies.
func mechanicStep(jsonOut bool, name string, work func() mechanicRepairAction) mechanicRepairAction {
	return mechanicStepTo(os.Stdout, jsonOut, name, work)
}

// mechanicStepTo is the writer-injectable core of mechanicStep, separated so the
// spinner/render contract is unit-testable against a buffer.
func mechanicStepTo(w io.Writer, jsonOut bool, name string, work func() mechanicRepairAction) mechanicRepairAction {
	if jsonOut {
		return work()
	}
	_, _ = fmt.Fprint(w, "  ")
	stop := core.SpinWhileBlocking(w)
	action := work()
	stop()
	action.Name = name
	printMechanicActionBodyTo(w, action)
	return action
}

func mechanicActionDisplayName(name string) string {
	switch name {
	case mechanicCheckFalseCapabilityDenialMem:
		return "capability_denials"
	case mechanicQuarantineRetentionAction:
		return "quarantine_retention"
	default:
		return name
	}
}

func mechanicDisplayStatus(status, detail string) string {
	if status != "skipped" {
		return status
	}
	lower := strings.ToLower(detail)
	if strings.Contains(lower, "exists") ||
		strings.Contains(lower, "already") ||
		strings.Contains(lower, "no stale") ||
		strings.Contains(lower, "no sensitive") ||
		strings.Contains(lower, "permissions already tight") ||
		strings.Contains(lower, "found ") {
		return "healthy"
	}
	return status
}

func mechanicStatusIcon(status string) string {
	theme := mechanicCLITheme()
	switch status {
	case "healthy":
		return theme.IconOk()
	case "repaired":
		return theme.IconGear()
	case mechanicStatusNeedsManualAction:
		return theme.IconWarn()
	case "failed":
		return theme.IconError()
	default:
		return theme.CLIGrayText(core.GlyphNeutral)
	}
}

func mechanicStatusText(status string) string {
	theme := mechanicCLITheme()
	switch status {
	case "healthy":
		return theme.CLISuccess(status)
	case "repaired":
		return theme.CLIAccent(status)
	case mechanicStatusNeedsManualAction:
		return theme.CLIWarn(status)
	case "failed":
		return theme.CLIError(status)
	default:
		return theme.CLIMuted(status)
	}
}

func mechanicCLITheme() *core.Theme {
	return core.ResolveTheme(
		core.ParseColorMode(viper.GetString("color")),
		core.ParseThemeVariant(viper.GetString("theme")),
	)
}
