package updatecmd

import (
	"fmt"

	"github.com/spf13/viper"

	"roboticus/internal/core"
)

// upgrade_style.go applies the shared CLI design language (internal/core theme:
// section titles, status glyphs, accent/muted colors) to the install/upgrade
// surface, so `roboticus upgrade` reads like the rest of the product (the
// mechanic, status, etc.) instead of a wall of plain fmt.Println lines.

func upgradeTheme() *core.Theme {
	return core.ResolveTheme(
		core.ParseColorMode(viper.GetString("color")),
		core.ParseThemeVariant(viper.GetString("theme")),
	)
}

// printUpgradeSection prints a "▌ Title" section heading with the same
// whitespace the mechanic uses — a blank line before, a 2-space indent on the
// rule, and a blank line after — so sections breathe instead of crowding the
// status lines beneath them.
func printUpgradeSection(title string) {
	fmt.Printf("\n  %s\n\n", upgradeTheme().CLISectionTitle(title))
}

// printUpgradeStep marks an in-progress action (download/fetch) with the action
// arrow.
func printUpgradeStep(format string, a ...any) {
	t := upgradeTheme()
	fmt.Printf("  %s%s\n", t.IconAction(), fmt.Sprintf(format, a...))
}

// printUpgradeOK marks a successful change with the success glyph + success color.
func printUpgradeOK(format string, a ...any) {
	t := upgradeTheme()
	fmt.Printf("  %s%s\n", t.IconOk(), t.CLISuccess(fmt.Sprintf(format, a...)))
}

// printUpgradeSkip marks an unchanged/already-current component, muted so it
// recedes behind real changes.
func printUpgradeSkip(format string, a ...any) {
	t := upgradeTheme()
	fmt.Printf("  %s %s\n", core.CLIBullet, t.CLIMuted(fmt.Sprintf(format, a...)))
}

// printUpgradeWarn marks a non-fatal skipped component with the warn glyph.
func printUpgradeWarn(format string, a ...any) {
	t := upgradeTheme()
	fmt.Printf("  %s%s\n", t.IconWarn(), t.CLIWarn(fmt.Sprintf(format, a...)))
}
