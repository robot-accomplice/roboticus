package core

import "testing"

func TestDecorationGlyphsAreNonEmpty(t *testing.T) {
	glyphs := []string{
		CLISectionPrefix,
		CLIRuleChar,
		CLIMissingMark,
		CLIBullet,
		GlyphOK,
		GlyphGear,
		GlyphError,
		GlyphWarn,
		GlyphArrow,
		GlyphStar,
		GlyphExclamation,
		StatusOpen,
		StatusHalfOpen,
		StatusClosed,
		StatusNeutral,
		MechanicRepair,
		ChannelRobotPrefix,
		MaintenanceRoutedPrefix,
	}
	for _, glyph := range glyphs {
		if glyph == "" {
			t.Fatal("decoration glyph must not be empty")
		}
	}
}
