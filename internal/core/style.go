package core

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Terminal theme system — mirrors Rust's crates/roboticus-core/src/style.rs.
// Provides color codes, icons, and typewriter effects for user-facing output.
// ---------------------------------------------------------------------------

// ThemeVariant selects the color palette for terminal output.
type ThemeVariant int

const (
	// ThemeAiPurple is the default — purple accent with lavender body text.
	ThemeAiPurple ThemeVariant = iota
	// ThemeCrtGreen emulates a CRT terminal with green phosphor.
	ThemeCrtGreen
	// ThemeCrtOrange emulates a CRT terminal with orange/amber phosphor.
	ThemeCrtOrange
	// ThemeTerminal uses bold-only styling for maximum compatibility.
	ThemeTerminal
	// ThemeSolarized uses Ethan Schoonover's Solarized palette (dark variant).
	ThemeSolarized
	// ThemeCyberpunk uses neon pink/cyan/green on deep purple.
	ThemeCyberpunk
	// ThemeMinimal uses bold-only styling with no ANSI colors or nerdfonts.
	ThemeMinimal
)

// ColorMode controls how color enablement is determined.
type ColorMode int

const (
	// ColorAuto detects from NO_COLOR env var and TTY status.
	ColorAuto ColorMode = iota
	// ColorAlways forces colors on regardless of environment.
	ColorAlways
	// ColorNever disables all color output.
	ColorNever
)

// CLISectionPrefix is the shared section marker for human-facing CLI output.
const CLISectionPrefix = "▌ "

// Theme holds the resolved terminal style configuration.
type Theme struct {
	enabled  bool
	draw     bool
	variant  ThemeVariant
	nerdmode bool
}

// DetectTheme creates a Theme with automatic color/TTY detection.
func DetectTheme() *Theme {
	return ResolveTheme(ColorAuto, ThemeAiPurple)
}

// ResolveTheme creates a Theme with explicit color mode and variant.
func ResolveTheme(mode ColorMode, variant ThemeVariant) *Theme {
	var enabled bool
	switch mode {
	case ColorAlways:
		enabled = true
	case ColorNever:
		enabled = false
	case ColorAuto:
		noColor := os.Getenv("NO_COLOR")
		if noColor != "" {
			enabled = false
		} else {
			// Check if stderr is a terminal.
			fi, err := os.Stderr.Stat()
			if err == nil {
				enabled = fi.Mode()&os.ModeCharDevice != 0
			}
		}
	}
	return &Theme{
		enabled: enabled,
		draw:    false, // draw is opt-in via --nerdmode; typewrite adds ~6s to boot
		variant: variant,
	}
}

// PlainTheme returns a Theme with all styling disabled.
func PlainTheme() *Theme {
	return &Theme{}
}

// WithDraw enables or disables typewriter effects.
func (t *Theme) WithDraw(draw bool) *Theme {
	t.draw = draw
	return t
}

// WithNerdMode enables ASCII-only icons.
func (t *Theme) WithNerdMode(nerd bool) *Theme {
	t.nerdmode = nerd
	return t
}

// ColorsEnabled reports whether ANSI color codes are active.
func (t *Theme) ColorsEnabled() bool { return t.enabled }

// DrawEnabled reports whether typewriter effects are active.
func (t *Theme) DrawEnabled() bool { return t.draw }

// Variant returns the active color palette.
func (t *Theme) Variant() ThemeVariant { return t.variant }

// ---------------------------------------------------------------------------
// Icons — Rust parity: nerdmode gives ASCII, default gives unicode/emoji.
// ---------------------------------------------------------------------------

// IconOk returns the success icon.
func (t *Theme) IconOk() string {
	if t.nerdmode || t.variant == ThemeMinimal {
		return "[OK]"
	}
	return "✓"
}

// IconAction returns the action/progress icon.
func (t *Theme) IconAction() string {
	if t.nerdmode || t.variant == ThemeMinimal {
		return "[>>]"
	}
	return "→"
}

// IconWarn returns the warning icon.
func (t *Theme) IconWarn() string {
	if t.nerdmode || t.variant == ThemeMinimal {
		return "[!!]"
	}
	return "⚠"
}

// IconError returns the error icon.
func (t *Theme) IconError() string {
	if t.nerdmode || t.variant == ThemeMinimal {
		return "[XX]"
	}
	return "✗"
}

// IconDetail returns the detail/sub-item icon.
func (t *Theme) IconDetail() string {
	if t.nerdmode || t.variant == ThemeMinimal {
		return ">"
	}
	return "→"
}

// ---------------------------------------------------------------------------
// ANSI color codes — variant-specific palette.
// ---------------------------------------------------------------------------

// Accent returns the emphasis color escape code.
func (t *Theme) Accent() string {
	if !t.enabled {
		return ""
	}
	switch t.variant {
	case ThemeAiPurple:
		return "\x1b[38;5;177m"
	case ThemeCrtGreen:
		return "\x1b[38;5;46m"
	case ThemeCrtOrange:
		return "\x1b[38;5;208m"
	case ThemeTerminal:
		return "\x1b[1m"
	case ThemeSolarized:
		return "\x1b[38;2;42;161;152m" // #2aa198 cyan
	case ThemeCyberpunk:
		return "\x1b[38;2;255;42;109m" // #ff2a6d hot pink
	case ThemeMinimal:
		return "\x1b[1m"
	}
	return ""
}

// Dim returns the body-text color escape code.
func (t *Theme) Dim() string {
	if !t.enabled {
		return ""
	}
	switch t.variant {
	case ThemeAiPurple:
		return "\x1b[38;5;146m"
	case ThemeCrtGreen:
		return "\x1b[38;5;40m"
	case ThemeCrtOrange:
		return "\x1b[38;5;172m"
	case ThemeTerminal:
		return ""
	case ThemeSolarized:
		return "\x1b[38;2;131;148;150m" // #839496 base0
	case ThemeCyberpunk:
		return "\x1b[38;2;5;217;232m" // #05d9e8 cyan
	case ThemeMinimal:
		return ""
	}
	return ""
}

// Bold returns the bold escape code.
func (t *Theme) Bold() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[1m"
}

// Reset returns the soft-reset escape code (with variant tint).
func (t *Theme) Reset() string {
	if !t.enabled {
		return ""
	}
	switch t.variant {
	case ThemeAiPurple:
		return "\x1b[0m\x1b[38;5;146m"
	case ThemeCrtGreen:
		return "\x1b[0m\x1b[38;5;40m"
	case ThemeCrtOrange:
		return "\x1b[0m\x1b[38;5;172m"
	case ThemeTerminal:
		return "\x1b[0m"
	case ThemeSolarized:
		return "\x1b[0m\x1b[38;2;131;148;150m"
	case ThemeCyberpunk:
		return "\x1b[0m\x1b[38;2;5;217;232m"
	case ThemeMinimal:
		return "\x1b[0m"
	}
	return "\x1b[0m"
}

// HardReset returns the plain ANSI reset (no tint).
func (t *Theme) HardReset() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[0m"
}

// Warn returns the warning color (bright yellow).
func (t *Theme) Warn() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[93m"
}

// Error returns the error color (bright red).
func (t *Theme) Error() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[91m"
}

// Success returns the success color (bright green).
func (t *Theme) Success() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[92m"
}

// Info returns the info color (bright cyan).
func (t *Theme) Info() string {
	if !t.enabled {
		return ""
	}
	return "\x1b[96m"
}

// Colorize wraps text in code and a hard reset when colors are enabled.
func (t *Theme) Colorize(code, text string) string {
	if !t.enabled || code == "" || text == "" {
		return text
	}
	return code + text + t.HardReset()
}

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

// CLISectionTitle renders a shared human-facing CLI section heading. Commands
// may still apply their own indentation, but the marker and accent treatment
// stay centralized so CLI output has one visual grammar.
func (t *Theme) CLISectionTitle(title string) string {
	return t.CLIAccent(CLISectionPrefix + strings.TrimSpace(title))
}

// CLIFieldLabel renders a padded field label for key/value blocks.
func (t *Theme) CLIFieldLabel(label string, width int) string {
	if width <= 0 {
		return t.CLIMuted(label)
	}
	return t.CLIMuted(fmt.Sprintf("%-*s", width, label))
}

// CLIRule renders a muted horizontal rule for compact CLI tables.
func (t *Theme) CLIRule(width int) string {
	if width <= 0 {
		return ""
	}
	return t.CLIMuted(strings.Repeat("─", width))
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

// ---------------------------------------------------------------------------
// Typewriter effects — character-by-character output.
// ---------------------------------------------------------------------------

// Typewrite prints text to stderr character-by-character.
// ANSI escape sequences are emitted instantly (no per-char delay).
func (t *Theme) Typewrite(text string, delayMs int) {
	if !t.draw || delayMs == 0 {
		fmt.Fprint(os.Stderr, text)
		return
	}

	w := os.Stderr
	inEscape := false
	for _, ch := range text {
		_, _ = fmt.Fprintf(w, "%c", ch)
		if ch == '\x1b' {
			inEscape = true
			continue
		}
		if inEscape {
			if ch == 'm' {
				inEscape = false
			}
			continue
		}
		if ch == '\n' {
			continue
		}
		flush(w)
		time.Sleep(time.Duration(delayMs) * time.Millisecond)
	}
}

// TypewriteLine prints text with typewriter effect followed by a newline.
func (t *Theme) TypewriteLine(text string, delayMs int) {
	t.Typewrite(text, delayMs)
	fmt.Fprintln(os.Stderr)
}

// flush syncs the writer if it supports Sync (os.File does).
func flush(w io.Writer) {
	if f, ok := w.(*os.File); ok {
		_ = f.Sync()
	}
}

// ---------------------------------------------------------------------------
// Spinner frames for activity indicators.
// ---------------------------------------------------------------------------

// SpinnerFrames is the braille spinner animation sequence.
var SpinnerFrames = []rune{'⠋', '⠙', '⠹', '⠸', '⠼', '⠴', '⠦', '⠧', '⠇', '⠏'}

// SpinnerFrame returns the spinner character for the given tick.
func SpinnerFrame(tick int) rune {
	return SpinnerFrames[tick%len(SpinnerFrames)]
}

// ---------------------------------------------------------------------------
// ParseThemeVariant resolves a string flag to a ThemeVariant.
// ---------------------------------------------------------------------------

// ParseThemeVariant converts a CLI flag string to a ThemeVariant.
func ParseThemeVariant(s string) ThemeVariant {
	switch strings.ToLower(s) {
	case "green", "crt-green":
		return ThemeCrtGreen
	case "orange", "crt-orange":
		return ThemeCrtOrange
	case "terminal", "plain":
		return ThemeTerminal
	case "solarized":
		return ThemeSolarized
	case "cyberpunk":
		return ThemeCyberpunk
	case "minimal":
		return ThemeMinimal
	default:
		return ThemeAiPurple
	}
}

// ParseColorMode converts a CLI flag string to a ColorMode.
func ParseColorMode(s string) ColorMode {
	switch strings.ToLower(s) {
	case "always":
		return ColorAlways
	case "never":
		return ColorNever
	default:
		return ColorAuto
	}
}
