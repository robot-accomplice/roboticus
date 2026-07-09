package core

// Shared ASCII and Unicode decoration glyphs for CLI output, channel
// formatters, and status surfaces. Prefer these constants over inline literals
// so visual grammar stays consistent across the codebase.
//
// Theme.Icon* methods select ASCII nerdmode fallbacks when appropriate; fixed
// chat/channel surfaces (Telegram, Signal) use the Unicode forms below.

// Section and table structure.
const (
	CLISectionPrefix = "▌ "
	CLIRuleChar      = "─"
)

// Punctuation and list markers.
const (
	CLIMissingMark = "-" // dash for missing/empty table cells
	CLIBullet      = "•"
)

// Status glyphs — Unicode default forms used by Theme and boot output.
const (
	GlyphOK    = "✓ "
	GlyphError = "✗ "
	// GlyphWarn / GlyphGear carry a text-presentation variation selector (U+FE0E) so
	// U+26A0 / U+2699 render as a single-cell TEXT glyph instead of a 2-cell emoji.
	// Without it Windows Terminal renders them emoji-wide and swallows the trailing
	// space, jamming the following label ("⚠config"). The selector is zero-width in
	// CLIVisibleWidth (CLIStripANSI drops it), so column math is unaffected.
	GlyphWarn    = "⚠︎ "
	GlyphArrow   = "→ "
	GlyphGear    = "⚙︎ "
	GlyphNeutral = "○ "
)

// Status glyphs — ASCII nerdmode / minimal-theme fallbacks.
const (
	GlyphOKASCII     = "[OK]"
	GlyphErrorASCII  = "[XX]"
	GlyphWarnASCII   = "[!!]"
	GlyphActionASCII = "[>>]"
	GlyphDetailASCII = ">"
	GlyphGearASCII   = "[~]"
)

// Semantic highlights for operator tables (for example models exercise).
const (
	GlyphStar        = "★"
	GlyphExclamation = "!"
)

// Traffic-light status indicators for chat and breaker surfaces.
const (
	StatusOpen     = "🔴 "
	StatusHalfOpen = "🟡 "
	StatusClosed   = "🟢 "
	StatusNeutral  = "⚪ "
)

// Mechanic repair workflow glyphs.
const (
	MechanicRepair = "🛠️ "
)

// Channel format prefixes.
const (
	ChannelRobotPrefix = "🤖 "
)

// Maintenance routing notice.
const (
	MaintenanceRoutedPrefix = "📡 "
)
