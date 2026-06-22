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
	CLIMissingMark = "—" // em dash for missing/empty table cells
	CLIBullet      = "•"
)

// Status glyphs — Unicode default forms used by Theme and boot output.
const (
	GlyphOK      = "✓ "
	GlyphError   = "✗ "
	GlyphWarn    = "⚠ "
	GlyphArrow   = "→ "
	GlyphGear    = "⚙ "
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
