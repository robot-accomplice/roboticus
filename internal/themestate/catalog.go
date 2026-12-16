package themestate

import (
	"sort"
	"strings"
	"sync"
)

// ThemeRegistryBaseURL is the base URL used by hardcoded catalog texture URLs.
var ThemeRegistryBaseURL = "https://kopos.ai/registry/themes"

var catalogMu sync.RWMutex

// DefaultThemeID is the theme a dashboard shows until its user picks one, and the active theme
// of a store that has none. It is the one place to change the default.
const DefaultThemeID = "light"

// builtinThemes is the one source of the builtin palettes. The dashboard page is assembled
// with a stylesheet and a manifest list generated from it (BuiltinThemeCSS), so the page, the
// themes topic and the theme previews cannot disagree. Each palette sets every colour token
// the dashboard reads; muted text meets WCAG AA (4.5:1) on --surface-2.
var builtinThemes = []ThemeManifest{
	{ID: "light", Name: "Light", Description: "A light, plain palette: white and grey panels, slate text and one blue accent.", Author: "Kopos", Swatch: "#1d4ed8",
		Variables: map[string]string{
			"--bg": "#f3f4f6", "--surface": "#ffffff", "--surface-2": "#ffffff", "--surface-3": "#f3f4f6", "--surface-4": "#e5e7eb",
			"--border": "#cfd5de", "--border-ghost": "rgba(15, 23, 42, 0.10)",
			"--text": "#111827", "--muted": "#4b5563", "--outline": "#6b7280",
			"--accent": "#1d4ed8", "--accent-dim": "rgba(29, 78, 216, 0.10)", "--accent-glow": "rgba(29, 78, 216, 0.25)",
			"--secondary": "#334155", "--tertiary": "#0e7490",
			"--success": "#15803d", "--warning": "#b45309", "--error": "#b91c1c",
			"--crt-vignette": "transparent",
			"--robot-color":  "#1d4ed8",
			"--overlay":      "#0f172a", "--on-accent": "#ffffff", "--shadow-ink": "#94a3b8", "--shadow-tint": "#94a3b8", "--shade": "#cbd5e1",
			"--font-headline": "'Inter', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
			"--tok-num":       "#b45309",
		},
		Version: "1.0.0", Source: "builtin"},
	{ID: "ai-purple", Name: "Geek", Description: "The original Kopos control-room palette: dark blue panels, violet accents and a crisp operator feel.", Author: "Kopos", Swatch: "#c180ff",
		Variables: map[string]string{
			"--bg": "#060e20", "--surface": "#081329", "--surface-2": "#0c1a36", "--surface-3": "#11224a", "--surface-4": "#16264f",
			"--border": "#38476d", "--border-ghost": "rgba(56, 71, 109, 0.45)",
			"--text": "#dee5ff", "--muted": "#9baad6", "--outline": "#65759e",
			"--accent": "#c180ff", "--accent-dim": "rgba(193, 128, 255, 0.15)", "--accent-glow": "rgba(193, 128, 255, 0.4)",
			"--secondary": "#c0c1ff", "--tertiary": "#7de9ff",
			"--success": "#22c55e", "--warning": "#eab308", "--error": "#fd6f85",
			"--crt-vignette": "rgba(0,0,0,0.35)",
			"--robot-color":  "#c180ff",
			"--overlay":      "#ffffff", "--on-accent": "#000000", "--shadow-ink": "#000000", "--shadow-tint": "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", "--font-headline": "'Space Grotesk', 'Inter', sans-serif",
		},
		Version: "1.1.0", Source: "builtin"},
	{ID: "crt-orange", Name: "CRT Orange", Description: "A warm phosphor console look with amber text, dark glass panels, and bunker-terminal energy.", Author: "Kopos", Swatch: "#ff8c00",
		Variables: map[string]string{
			"--bg": "#0c0800", "--surface": "#1a1200", "--surface-2": "#241a00", "--surface-3": "#2e2200", "--surface-4": "#3a2b00",
			"--border": "#4d3800", "--border-ghost": "rgba(77, 56, 0, 0.20)",
			"--text": "#ffcc66", "--muted": "#ad7a3d", "--outline": "#8a6128",
			"--accent": "#ff8c00", "--accent-dim": "rgba(255, 140, 0, 0.15)", "--accent-glow": "rgba(255, 140, 0, 0.4)",
			"--secondary": "#ffaa44", "--tertiary": "#ffcc00",
			"--success": "#ffaa00", "--warning": "#ff6600", "--error": "#ff3300",
			"--crt-scanline": "rgba(0,0,0,0.1)", "--crt-vignette": "rgba(0,0,0,0.4)",
			"--text-glow": "rgba(255,140,0,0.15)", "--robot-color": "#ff8c00",
			"--overlay": "#ffffff", "--on-accent": "#000000", "--shadow-ink": "#000000", "--shadow-tint": "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", "--font-headline": "'Space Grotesk', 'Inter', sans-serif",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "radial-gradient(ellipse at 50% 50%, rgba(255,140,0,0.04) 0%, transparent 70%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=VT323&display=swap"},
		Version: "1.1.0", Source: "builtin"},
	{ID: "crt-green", Name: "CRT Green", Description: "Classic monochrome terminal phosphor with green glow, dense contrast, and old-school ops-room restraint.", Author: "Kopos", Swatch: "#00ff41",
		Variables: map[string]string{
			"--bg": "#000c00", "--surface": "#001a00", "--surface-2": "#002600", "--surface-3": "#003300", "--surface-4": "#004400",
			"--border": "#005500", "--border-ghost": "rgba(0, 85, 0, 0.20)",
			"--text": "#33ff33", "--muted": "#1b9d33", "--outline": "#167e25",
			"--accent": "#00ff41", "--accent-dim": "rgba(0, 255, 65, 0.12)", "--accent-glow": "rgba(0, 255, 65, 0.4)",
			"--secondary": "#66ff88", "--tertiary": "#00ffcc",
			"--success": "#00ff41", "--warning": "#99ff33", "--error": "#ff3333",
			"--crt-scanline": "rgba(0,0,0,0.12)", "--crt-vignette": "rgba(0,0,0,0.45)",
			"--text-glow": "rgba(0,255,65,0.2)", "--robot-color": "#00ff41",
			"--overlay": "#ffffff", "--on-accent": "#000000", "--shadow-ink": "#000000", "--shadow-tint": "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", "--font-headline": "'Space Grotesk', 'Inter', sans-serif",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "radial-gradient(ellipse at 50% 50%, rgba(0,255,65,0.04) 0%, transparent 70%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=VT323&display=swap"},
		Version: "1.1.0", Source: "builtin"},
	{ID: "psychedelic-freakout", Name: "Psychedelic Freakout", Description: "A maximalist neon chaos mode with saturated gradients and unmistakably unserious operator vibes.", Author: "Kopos", Swatch: "linear-gradient(135deg,#ff00ff,#00ffcc,#ffff00)",
		Variables: map[string]string{
			"--bg": "#0a0012", "--surface": "#150025", "--surface-2": "#1e0035", "--surface-3": "#2a0050", "--surface-4": "#350068",
			"--border": "#4a0080", "--border-ghost": "rgba(74, 0, 128, 0.20)",
			"--text": "#f0e0ff", "--muted": "#9966cc", "--outline": "#7c4aad",
			"--accent": "#ff00ff", "--accent-dim": "rgba(255, 0, 255, 0.15)", "--accent-glow": "rgba(255, 0, 255, 0.4)",
			"--secondary": "#cc66ff", "--tertiary": "#00ffcc",
			"--success": "#00ffcc", "--warning": "#ffff00", "--error": "#ff0066",
			"--crt-scanline": "rgba(0,0,0,0.06)", "--crt-vignette": "rgba(0,0,0,0.3)",
			"--text-glow": "rgba(255,0,255,0.15)", "--robot-color": "#ff00ff",
			"--overlay": "#ffffff", "--on-accent": "#000000", "--shadow-ink": "#000000", "--shadow-tint": "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", "--font-headline": "'Space Grotesk', 'Inter', sans-serif",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "linear-gradient(135deg, rgba(255,0,255,0.05) 0%, rgba(0,255,255,0.05) 33%, rgba(255,255,0,0.05) 66%, rgba(255,0,128,0.05) 100%)"},
		},
		// Bungee Shade is an outline display face: headings only, body text stays readable.
		Fonts: []string{"https://fonts.googleapis.com/css2?family=Bungee+Shade&display=swap"}, FontScope: FontScopeHeadline,
		Version: "1.1.0", Source: "builtin"},
}

var catalogThemes = []ThemeManifest{
	{ID: "parchment", Name: "Parchment", Description: "Warm parchment tones with elegant serif typography feel", Author: "Kopos", Swatch: "#d4a574",
		Variables: map[string]string{
			"--bg": "#2a2118", "--surface": "#352a1f", "--surface-2": "#3f3326",
			"--accent": "#c17f3a", "--text": "#f5e6c8", "--muted": "#b8a080",
			"--border":                 "#6b5540",
			"--theme-separator":        "linear-gradient(90deg, transparent, #8b5e3c 20%, #c17f3a 50%, #8b5e3c 80%, transparent)",
			"--theme-separator-height": "2px",
			"--theme-scrollbar":        "rgba(193,127,58,0.3)",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/parchment/textures/parchment.jpg"},
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "midnight-ocean", Name: "Midnight Ocean", Description: "Deep navy depths with teal accents and wave-inspired separators", Author: "Kopos", Swatch: "#0d9488",
		Variables: map[string]string{
			"--bg": "#0a1628", "--surface": "#0e1f3a", "--surface-2": "#132848",
			"--accent": "#0d9488", "--text": "#c8e1f5", "--muted": "#6b8ab0",
			"--border":                 "#1e3a5f",
			"--theme-body-texture":     "radial-gradient(ellipse at 50% 0%, rgba(13,148,136,0.08) 0%, transparent 60%)",
			"--theme-separator":        "linear-gradient(90deg, transparent, #0d9488 15%, #1e3a5f 50%, #0d9488 85%, transparent)",
			"--theme-separator-height": "2px",
			"--theme-scrollbar":        "rgba(13,148,136,0.3)",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/midnight-ocean/textures/ocean.jpg"},
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "solarized-dark", Name: "Solarized Dark", Description: "Ethan Schoonover's precision-engineered dark palette for low-fatigue reading", Author: "Kopos", Swatch: "#268bd2",
		Variables: map[string]string{
			"--bg": "#002b36", "--surface": "#073642", "--surface-2": "#0a4050",
			"--accent": "#268bd2", "--text": "#93a1a1", "--muted": "#657b83",
			"--border": "#2aa198",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "dracula", Name: "Dracula", Description: "The beloved dark theme with purple, pink, and green highlights", Author: "Kopos", Swatch: "#bd93f9",
		Variables: map[string]string{
			"--bg": "#282a36", "--surface": "#2d303e", "--surface-2": "#343746",
			"--accent": "#bd93f9", "--text": "#f8f8f2", "--muted": "#6272a4",
			"--border":          "#44475a",
			"--theme-scrollbar": "rgba(189,147,249,0.25)",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "nord", Name: "Nord", Description: "Arctic blue-gray palette inspired by the cold beauty of the Nordic wilderness", Author: "Kopos", Swatch: "#88c0d0",
		Variables: map[string]string{
			"--bg": "#2e3440", "--surface": "#3b4252", "--surface-2": "#434c5e",
			"--accent": "#88c0d0", "--text": "#eceff4", "--muted": "#81a1c1",
			"--border": "#4c566a",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "psychedelic-freakout-marble", Name: "Psychedelic Freakout Marble", Description: "Optional upgrade for Psychedelic Freakout with a packaged liquid-marble background texture", Author: "Kopos", Swatch: "#ff00ff",
		Variables: map[string]string{
			"--bg": "#14061d", "--surface": "#270d38", "--surface-2": "#3a1553",
			"--accent": "#ff4ff8", "--text": "#fff4a8", "--muted": "#8fffe5",
			"--border": "#ff8ef2", "--highlight": "#00ffcc", "--secondary": "#ffff00",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "bundled", Value: "psychedelic-freakout-marble/body.jpg"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Bungee+Shade&display=swap"}, FontScope: FontScopeHeadline,
		Version: "1.0.0", Source: "catalog"},
	{ID: "solarized-cyan", Name: "Solarized Cyan", Description: "Solarized variant with cyan accent and noise texture", Author: "Kopos", Swatch: "#2aa198",
		Variables: map[string]string{
			"--bg": "#002b36", "--surface": "#073642", "--surface-2": "#0a4050",
			"--accent": "#2aa198", "--text": "#839496", "--muted": "#657b83",
			"--border": "#586e75", "--highlight": "#b58900", "--secondary": "#268bd2",
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Source+Code+Pro:wght@400;600&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "cyberpunk", Name: "Cyberpunk", Description: "Neon-soaked dystopian interface with scanline overlay", Author: "Kopos", Swatch: "#ff2a6d",
		Variables: map[string]string{
			"--bg": "#0d0221", "--surface": "#1a0a2e", "--surface-2": "#240e3e",
			"--accent": "#ff2a6d", "--text": "#05d9e8", "--muted": "#7b6b8a",
			"--border": "#3a1a5e", "--highlight": "#01ff70", "--secondary": "#05d9e8",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/cyberpunk/textures/scanlines.png", Tile: true},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=JetBrains+Mono:wght@400;700&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "minimal", Name: "Minimal", Description: "High-contrast grayscale with no distractions, accessibility focused", Author: "Kopos", Swatch: "#ffffff",
		Variables: map[string]string{
			"--bg": "#1a1a1a", "--surface": "#2a2a2a", "--surface-2": "#333333",
			"--accent": "#ffffff", "--text": "#cccccc", "--muted": "#888888",
			"--border": "#444444", "--highlight": "#e0e0e0", "--secondary": "#999999",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "tokyo-night", Name: "Tokyo Night", Description: "Neon-soaked night palette inspired by Tokyo's glowing skyline", Author: "Kopos", Swatch: "#7aa2f7",
		Variables: map[string]string{
			"--bg": "#1a1b26", "--surface": "#24283b", "--surface-2": "#2a2e42",
			"--accent": "#7aa2f7", "--text": "#c0caf5", "--muted": "#565f89",
			"--border": "#3b4261", "--highlight": "#e0af68", "--secondary": "#9ece6a",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/tokyo-night/textures/skyline.jpg"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=JetBrains+Mono:wght@400;500&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "ancient-castle", Name: "Ancient Castle", Description: "Dark medieval fortress with stone and iron, for the keeper of secrets", Author: "Kopos", Swatch: "#8b7355",
		Variables: map[string]string{
			"--bg": "#1a1510", "--surface": "#2a2318", "--surface-2": "#352d20",
			"--accent": "#8b7355", "--text": "#d4c8a8", "--muted": "#9b8b6f",
			"--border": "#5a4a35", "--highlight": "#c4a265", "--secondary": "#6b5b42",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/ancient-castle/textures/castle.jpg"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=MedievalSharp&display=swap"},
		Version: "1.0.0", Source: "catalog"},
}

func BuiltinThemes() []ThemeManifest {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	return cloneManifests(builtinThemes)
}

// IsReservedThemeID reports whether id belongs to a builtin or catalog theme.
// These ids are resolved ahead of DB-installed content in FindThemeByID, so an
// app-bundled theme reusing one would be silently shadowed; callers installing
// custom themes use this to reject the collision instead.
func IsReservedThemeID(id string) bool {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	for _, t := range builtinThemes {
		if t.ID == id {
			return true
		}
	}
	for _, t := range catalogThemes {
		if t.ID == id {
			return true
		}
	}
	return false
}

func CatalogThemes() []ThemeManifest {
	catalogMu.RLock()
	defer catalogMu.RUnlock()
	return cloneManifests(catalogThemes)
}

// clone returns a manifest that shares NO mutable state with the receiver.
//
// A plain struct copy of a ThemeManifest is a TRAP: Variables, Textures, and Fonts are a map,
// a map, and a slice, so the copy aliases all three. The catalog and builtin templates are
// package globals, so anything that copies an entry out and writes to one of those fields rewrites
// the GLOBAL for the life of the process -- which is exactly how installing a themed catalog entry
// once made every later install of it silently ship without its texture.
//
// catalogMu does not help: it serialises access to the SLICES, not to the maps a caller carries
// away, so a caller mutating an aliased map races every other reader holding the read lock.
func (m ThemeManifest) clone() ThemeManifest {
	out := m
	if m.Variables != nil {
		out.Variables = make(map[string]string, len(m.Variables))
		for k, v := range m.Variables {
			out.Variables[k] = v
		}
	}
	if m.Textures != nil {
		out.Textures = make(map[string]ThemeTexture, len(m.Textures))
		for k, v := range m.Textures {
			out.Textures[k] = v
		}
	}
	if m.Fonts != nil {
		out.Fonts = append([]string(nil), m.Fonts...)
	}
	return out
}

// cloneManifests deep-copies a template slice so callers cannot reach back into the globals.
func cloneManifests(src []ThemeManifest) []ThemeManifest {
	out := make([]ThemeManifest, 0, len(src))
	for _, m := range src {
		out = append(out, m.clone())
	}
	return out
}

// BuiltinThemeCSS renders the builtin palettes as CSS custom properties, one block per theme.
// The default theme (DefaultThemeID) is also the :root palette, so the page has one before any
// theme is chosen. Keys are sorted so the output is stable.
func BuiltinThemeCSS() string {
	var b strings.Builder
	for _, t := range BuiltinThemes() {
		sel := `[data-theme="` + t.ID + `"]`
		if t.ID == DefaultThemeID {
			sel = ":root, " + sel
		}
		b.WriteString(sel + " {\n")
		keys := make([]string, 0, len(t.Variables))
		for k := range t.Variables {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			b.WriteString("  " + k + ": " + t.Variables[k] + ";\n")
		}
		b.WriteString("}\n")
	}
	return b.String()
}
