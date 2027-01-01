package themestate

import (
	"sort"
	"strings"
	"sync"
)

// Shared CSS custom property names and font stacks for built-in themes.
const (
	cssVarSurface2       = "--surface-2"
	cssVarSurface3       = "--surface-3"
	cssVarSurface4       = "--surface-4"
	cssVarBorderGhost    = "--border-ghost"
	cssVarAccentDim      = "--accent-dim"
	cssVarAccentGlow     = "--accent-glow"
	cssVarSecondary      = "--secondary"
	cssVarTertiary       = "--tertiary"
	cssVarHighlight      = "--highlight"
	cssVarCRTVignette    = "--crt-vignette"
	cssVarCRTScanline    = "--crt-scanline"
	cssVarRobotColor     = "--robot-color"
	cssVarOnAccent       = "--on-accent"
	cssVarShadowInk      = "--shadow-ink"
	cssVarShadowTint     = "--shadow-tint"
	cssVarFontHeadline   = "--font-headline"
	cssVarTextGlow       = "--text-glow"
	cssVarThemeScrollbar = "--theme-scrollbar"
	cssFontSpaceGrotesk  = "'Space Grotesk', 'Inter', sans-serif"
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
	{ID: "light", Name: "Light", Description: "A light, plain palette: white and grey panels, slate text and one blue accent.", Author: "Roboticus", Swatch: "#1d4ed8",
		Variables: map[string]string{
			"--bg": "#f3f4f6", "--surface": "#ffffff", cssVarSurface2: "#ffffff", cssVarSurface3: "#f3f4f6", cssVarSurface4: "#e5e7eb",
			"--border": "#cfd5de", cssVarBorderGhost: "rgba(15, 23, 42, 0.10)",
			"--text": "#111827", "--muted": "#4b5563", "--outline": "#6b7280",
			"--accent": "#1d4ed8", cssVarAccentDim: "rgba(29, 78, 216, 0.10)", cssVarAccentGlow: "rgba(29, 78, 216, 0.25)",
			cssVarSecondary: "#334155", cssVarTertiary: "#0e7490",
			"--success": "#15803d", "--warning": "#b45309", "--error": "#b91c1c",
			cssVarCRTVignette: "transparent",
			cssVarRobotColor:  "#1d4ed8",
			"--overlay":       "#0f172a", cssVarOnAccent: "#ffffff", cssVarShadowInk: "#94a3b8", cssVarShadowTint: "#94a3b8", "--shade": "#cbd5e1",
			cssVarFontHeadline: "'Inter', -apple-system, BlinkMacSystemFont, 'Segoe UI', sans-serif",
			"--tok-num":        "#b45309",
		},
		Version: "1.0.0", Source: "builtin"},
	{ID: "ai-purple", Name: "Geek", Description: "The original Roboticus control-room palette: dark blue panels, violet accents and a crisp operator feel.", Author: "Roboticus", Swatch: "#c180ff",
		Variables: map[string]string{
			"--bg": "#060e20", "--surface": "#081329", cssVarSurface2: "#0c1a36", cssVarSurface3: "#11224a", cssVarSurface4: "#16264f",
			"--border": "#38476d", cssVarBorderGhost: "rgba(56, 71, 109, 0.45)",
			"--text": "#dee5ff", "--muted": "#9baad6", "--outline": "#65759e",
			"--accent": "#c180ff", cssVarAccentDim: "rgba(193, 128, 255, 0.15)", cssVarAccentGlow: "rgba(193, 128, 255, 0.4)",
			cssVarSecondary: "#c0c1ff", cssVarTertiary: "#7de9ff",
			"--success": "#22c55e", "--warning": "#eab308", "--error": "#fd6f85",
			cssVarCRTVignette: "rgba(0,0,0,0.35)",
			cssVarRobotColor:  "#c180ff",
			"--overlay":       "#ffffff", cssVarOnAccent: "#000000", cssVarShadowInk: "#000000", cssVarShadowTint: "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", cssVarFontHeadline: cssFontSpaceGrotesk,
		},
		Version: "1.1.0", Source: "builtin"},
	{ID: "crt-orange", Name: "CRT Orange", Description: "A warm phosphor console look with amber text, dark glass panels, and bunker-terminal energy.", Author: "Roboticus", Swatch: "#ff8c00",
		Variables: map[string]string{
			"--bg": "#0c0800", "--surface": "#1a1200", cssVarSurface2: "#241a00", cssVarSurface3: "#2e2200", cssVarSurface4: "#3a2b00",
			"--border": "#4d3800", cssVarBorderGhost: "rgba(77, 56, 0, 0.20)",
			"--text": "#ffcc66", "--muted": "#ad7a3d", "--outline": "#8a6128",
			"--accent": "#ff8c00", cssVarAccentDim: "rgba(255, 140, 0, 0.15)", cssVarAccentGlow: "rgba(255, 140, 0, 0.4)",
			cssVarSecondary: "#ffaa44", cssVarTertiary: "#ffcc00",
			"--success": "#ffaa00", "--warning": "#ff6600", "--error": "#ff3300",
			cssVarCRTScanline: "rgba(0,0,0,0.1)", cssVarCRTVignette: "rgba(0,0,0,0.4)",
			cssVarTextGlow: "rgba(255,140,0,0.15)", cssVarRobotColor: "#ff8c00",
			"--overlay": "#ffffff", cssVarOnAccent: "#000000", cssVarShadowInk: "#000000", cssVarShadowTint: "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", cssVarFontHeadline: cssFontSpaceGrotesk,
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "radial-gradient(ellipse at 50% 50%, rgba(255,140,0,0.04) 0%, transparent 70%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=VT323&display=swap"},
		Version: "1.1.0", Source: "builtin"},
	{ID: "crt-green", Name: "CRT Green", Description: "Classic monochrome terminal phosphor with green glow, dense contrast, and old-school ops-room restraint.", Author: "Roboticus", Swatch: "#00ff41",
		Variables: map[string]string{
			"--bg": "#000c00", "--surface": "#001a00", cssVarSurface2: "#002600", cssVarSurface3: "#003300", cssVarSurface4: "#004400",
			"--border": "#005500", cssVarBorderGhost: "rgba(0, 85, 0, 0.20)",
			"--text": "#33ff33", "--muted": "#1b9d33", "--outline": "#167e25",
			"--accent": "#00ff41", cssVarAccentDim: "rgba(0, 255, 65, 0.12)", cssVarAccentGlow: "rgba(0, 255, 65, 0.4)",
			cssVarSecondary: "#66ff88", cssVarTertiary: "#00ffcc",
			"--success": "#00ff41", "--warning": "#99ff33", "--error": "#ff3333",
			cssVarCRTScanline: "rgba(0,0,0,0.12)", cssVarCRTVignette: "rgba(0,0,0,0.45)",
			cssVarTextGlow: "rgba(0,255,65,0.2)", cssVarRobotColor: "#00ff41",
			"--overlay": "#ffffff", cssVarOnAccent: "#000000", cssVarShadowInk: "#000000", cssVarShadowTint: "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", cssVarFontHeadline: cssFontSpaceGrotesk,
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "radial-gradient(ellipse at 50% 50%, rgba(0,255,65,0.04) 0%, transparent 70%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=VT323&display=swap"},
		Version: "1.1.0", Source: "builtin"},
	{ID: "psychedelic-freakout", Name: "Psychedelic Freakout", Description: "A maximalist neon chaos mode with saturated gradients and unmistakably unserious operator vibes.", Author: "Roboticus", Swatch: "linear-gradient(135deg,#ff00ff,#00ffcc,#ffff00)",
		Variables: map[string]string{
			"--bg": "#0a0012", "--surface": "#150025", cssVarSurface2: "#1e0035", cssVarSurface3: "#2a0050", cssVarSurface4: "#350068",
			"--border": "#4a0080", cssVarBorderGhost: "rgba(74, 0, 128, 0.20)",
			"--text": "#f0e0ff", "--muted": "#9966cc", "--outline": "#7c4aad",
			"--accent": "#ff00ff", cssVarAccentDim: "rgba(255, 0, 255, 0.15)", cssVarAccentGlow: "rgba(255, 0, 255, 0.4)",
			cssVarSecondary: "#cc66ff", cssVarTertiary: "#00ffcc",
			"--success": "#00ffcc", "--warning": "#ffff00", "--error": "#ff0066",
			cssVarCRTScanline: "rgba(0,0,0,0.06)", cssVarCRTVignette: "rgba(0,0,0,0.3)",
			cssVarTextGlow: "rgba(255,0,255,0.15)", cssVarRobotColor: "#ff00ff",
			"--overlay": "#ffffff", cssVarOnAccent: "#000000", cssVarShadowInk: "#000000", cssVarShadowTint: "#060e20", "--shade": "#000000", "--tok-num": "#f0b95c", cssVarFontHeadline: cssFontSpaceGrotesk,
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "linear-gradient(135deg, rgba(255,0,255,0.05) 0%, rgba(0,255,255,0.05) 33%, rgba(255,255,0,0.05) 66%, rgba(255,0,128,0.05) 100%)"},
		},
		// Bungee Shade is an outline display face: headings only, body text stays readable.
		Fonts: []string{"https://fonts.googleapis.com/css2?family=Bungee+Shade&display=swap"}, FontScope: FontScopeHeadline,
		Version: "1.1.0", Source: "builtin"},
}

var catalogThemes = []ThemeManifest{
	{ID: "parchment", Name: "Parchment", Description: "Warm parchment tones with elegant serif typography feel", Author: "Roboticus", Swatch: "#d4a574",
		Variables: map[string]string{
			"--bg": "#2a2118", "--surface": "#352a1f", cssVarSurface2: "#3f3326",
			"--accent": "#c17f3a", "--text": "#f5e6c8", "--muted": "#b8a080",
			"--border":                 "#6b5540",
			"--theme-separator":        "linear-gradient(90deg, transparent, #8b5e3c 20%, #c17f3a 50%, #8b5e3c 80%, transparent)",
			"--theme-separator-height": "2px",
			cssVarThemeScrollbar:       "rgba(193,127,58,0.3)",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/parchment/textures/parchment.jpg"},
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "midnight-ocean", Name: "Midnight Ocean", Description: "Deep navy depths with teal accents and wave-inspired separators", Author: "Roboticus", Swatch: "#0d9488",
		Variables: map[string]string{
			"--bg": "#0a1628", "--surface": "#0e1f3a", cssVarSurface2: "#132848",
			"--accent": "#0d9488", "--text": "#c8e1f5", "--muted": "#6b8ab0",
			"--border":                 "#1e3a5f",
			"--theme-body-texture":     "radial-gradient(ellipse at 50% 0%, rgba(13,148,136,0.08) 0%, transparent 60%)",
			"--theme-separator":        "linear-gradient(90deg, transparent, #0d9488 15%, #1e3a5f 50%, #0d9488 85%, transparent)",
			"--theme-separator-height": "2px",
			cssVarThemeScrollbar:       "rgba(13,148,136,0.3)",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/midnight-ocean/textures/ocean.jpg"},
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "solarized-dark", Name: "Solarized Dark", Description: "Ethan Schoonover's precision-engineered dark palette for low-fatigue reading", Author: "Roboticus", Swatch: "#268bd2",
		Variables: map[string]string{
			"--bg": "#002b36", "--surface": "#073642", cssVarSurface2: "#0a4050",
			"--accent": "#268bd2", "--text": "#93a1a1", "--muted": "#657b83",
			"--border": "#2aa198",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "dracula", Name: "Dracula", Description: "The beloved dark theme with purple, pink, and green highlights", Author: "Roboticus", Swatch: "#bd93f9",
		Variables: map[string]string{
			"--bg": "#282a36", "--surface": "#2d303e", cssVarSurface2: "#343746",
			"--accent": "#bd93f9", "--text": "#f8f8f2", "--muted": "#6272a4",
			"--border":           "#44475a",
			cssVarThemeScrollbar: "rgba(189,147,249,0.25)",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "nord", Name: "Nord", Description: "Arctic blue-gray palette inspired by the cold beauty of the Nordic wilderness", Author: "Roboticus", Swatch: "#88c0d0",
		Variables: map[string]string{
			"--bg": "#2e3440", "--surface": "#3b4252", cssVarSurface2: "#434c5e",
			"--accent": "#88c0d0", "--text": "#eceff4", "--muted": "#81a1c1",
			"--border": "#4c566a",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "psychedelic-freakout-marble", Name: "Psychedelic Freakout Marble", Description: "Optional upgrade for Psychedelic Freakout with a packaged liquid-marble background texture", Author: "Roboticus", Swatch: "#ff00ff",
		Variables: map[string]string{
			"--bg": "#14061d", "--surface": "#270d38", cssVarSurface2: "#3a1553",
			"--accent": "#ff4ff8", "--text": "#fff4a8", "--muted": "#8fffe5",
			"--border": "#ff8ef2", cssVarHighlight: "#00ffcc", cssVarSecondary: "#ffff00",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "bundled", Value: "psychedelic-freakout-marble/body.jpg"},
		},
		Fonts: []string{"https://fonts.googleapis.com/css2?family=Bungee+Shade&display=swap"}, FontScope: FontScopeHeadline,
		Version: "1.0.0", Source: "catalog"},
	{ID: "solarized-cyan", Name: "Solarized Cyan", Description: "Solarized variant with cyan accent and noise texture", Author: "Roboticus", Swatch: "#2aa198",
		Variables: map[string]string{
			"--bg": "#002b36", "--surface": "#073642", cssVarSurface2: "#0a4050",
			"--accent": "#2aa198", "--text": "#839496", "--muted": "#657b83",
			"--border": "#586e75", cssVarHighlight: "#b58900", cssVarSecondary: "#268bd2",
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Source+Code+Pro:wght@400;600&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "cyberpunk", Name: "Cyberpunk", Description: "Neon-soaked dystopian interface with scanline overlay", Author: "Roboticus", Swatch: "#ff2a6d",
		Variables: map[string]string{
			"--bg": "#0d0221", "--surface": "#1a0a2e", cssVarSurface2: "#240e3e",
			"--accent": "#ff2a6d", "--text": "#05d9e8", "--muted": "#7b6b8a",
			"--border": "#3a1a5e", cssVarHighlight: "#01ff70", cssVarSecondary: "#05d9e8",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/cyberpunk/textures/scanlines.png", Tile: true},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=JetBrains+Mono:wght@400;700&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "minimal", Name: "Minimal", Description: "High-contrast grayscale with no distractions, accessibility focused", Author: "Roboticus", Swatch: "#ffffff",
		Variables: map[string]string{
			"--bg": "#1a1a1a", "--surface": "#2a2a2a", cssVarSurface2: "#333333",
			"--accent": "#ffffff", "--text": "#cccccc", "--muted": "#888888",
			"--border": "#444444", cssVarHighlight: "#e0e0e0", cssVarSecondary: "#999999",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "tokyo-night", Name: "Tokyo Night", Description: "Neon-soaked night palette inspired by Tokyo's glowing skyline", Author: "Roboticus", Swatch: "#7aa2f7",
		Variables: map[string]string{
			"--bg": "#1a1b26", "--surface": "#24283b", cssVarSurface2: "#2a2e42",
			"--accent": "#7aa2f7", "--text": "#c0caf5", "--muted": "#565f89",
			"--border": "#3b4261", cssVarHighlight: "#e0af68", cssVarSecondary: "#9ece6a",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "url", Value: ThemeRegistryBaseURL + "/tokyo-night/textures/skyline.jpg"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=JetBrains+Mono:wght@400;500&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "ancient-castle", Name: "Ancient Castle", Description: "Dark medieval fortress with stone and iron, for the keeper of secrets", Author: "Roboticus", Swatch: "#8b7355",
		Variables: map[string]string{
			"--bg": "#1a1510", "--surface": "#2a2318", cssVarSurface2: "#352d20",
			"--accent": "#8b7355", "--text": "#d4c8a8", "--muted": "#9b8b6f",
			"--border": "#5a4a35", cssVarHighlight: "#c4a265", cssVarSecondary: "#6b5b42",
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
