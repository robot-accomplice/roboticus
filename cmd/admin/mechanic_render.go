package admin

import (
	"fmt"
	"strings"

	"github.com/spf13/viper"

	"roboticus/internal/core"
)

func printMechanicBanner(repair bool) {
	theme := mechanicCLITheme()
	fmt.Println()
	printMechanicBannerArt(theme)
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
	status := mechanicDisplayStatus(action.Status, action.Detail)
	theme := mechanicCLITheme()
	icon := mechanicStatusIcon(status)
	name := theme.CLIFieldLabel(mechanicActionDisplayName(action.Name), mechanicActionNameWidth)
	value := mechanicStatusText(status) + " " + action.Detail
	fmt.Printf("  %s%s %s\n", icon, name, value)
	if action.SuggestedCommand != "" {
		fmt.Println(theme.CLIFieldLine("    ", "Suggested", action.SuggestedCommand, 12))
	}
}

func mechanicActionDisplayName(name string) string {
	switch name {
	case "false_capability_denial_memories":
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
	case "needs_manual_action":
		return core.StatusHalfOpen
	case "failed":
		return core.StatusOpen
	default:
		return core.StatusNeutral
	}
}

func mechanicStatusText(status string) string {
	theme := mechanicCLITheme()
	switch status {
	case "healthy":
		return theme.CLISuccess(status)
	case "repaired":
		return theme.CLIAccent(status)
	case "needs_manual_action":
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
