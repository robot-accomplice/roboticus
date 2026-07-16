package themestate

import "sync"

// ThemeRegistryBaseURL is the base URL used by hardcoded catalog texture URLs.
var ThemeRegistryBaseURL = "https://roboticus.ai/registry/themes"

var catalogMu sync.RWMutex

var builtinThemes = []ThemeManifest{
	{ID: "ai-purple", Name: "AI Purple", Description: "Default: purple accent with lavender body text", Author: "roboticus", Swatch: "#6366f1",
		Variables: map[string]string{
			"--bg": "#0a0a0a", "--surface": "#1a1a2e", "--accent": "#6366f1",
			"--text": "#e0e0e0", "--highlight": "#818cf8", "--secondary": "#a78bfa",
		},
		Textures: map[string]ThemeTexture{
			"noise": {Kind: "css", Value: "url(data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='4' height='4'%3E%3Crect width='4' height='4' fill='%230a0a0a'/%3E%3Crect width='1' height='1' fill='%231a1a2e' opacity='0.2'/%3E%3C/svg%3E)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Space+Grotesk:wght@400;500;600&display=swap"},
		Version: "1.0.0", Source: "builtin"},
	{ID: "crt-green", Name: "CRT Green", Description: "Phosphor green CRT terminal emulation", Author: "roboticus", Swatch: "#33ff33",
		Variables: map[string]string{
			"--bg": "#0a0a0a", "--surface": "#0d1a0d", "--accent": "#33ff33",
			"--text": "#b8ffb8", "--highlight": "#66ff66", "--secondary": "#1a3a1a",
		},
		Textures: map[string]ThemeTexture{
			"scanlines": {Kind: "css", Value: "repeating-linear-gradient(0deg, transparent, transparent 1px, rgba(0,0,0,0.15) 1px, rgba(0,0,0,0.15) 2px)"},
			"glow":      {Kind: "css", Value: "radial-gradient(ellipse at 50% 50%, rgba(51,255,51,0.04) 0%, transparent 70%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=VT323&display=swap"},
		Version: "1.0.0", Source: "builtin"},
	{ID: "crt-orange", Name: "CRT Orange", Description: "Amber phosphor CRT terminal emulation", Author: "roboticus", Swatch: "#ffb347",
		Variables: map[string]string{
			"--bg": "#0a0800", "--surface": "#1a1408", "--accent": "#ffb347",
			"--text": "#ffd9a0", "--highlight": "#ffcc66", "--secondary": "#3a2a10",
		},
		Textures: map[string]ThemeTexture{
			"scanlines": {Kind: "css", Value: "repeating-linear-gradient(0deg, transparent, transparent 1px, rgba(0,0,0,0.15) 1px, rgba(0,0,0,0.15) 2px)"},
			"glow":      {Kind: "css", Value: "radial-gradient(ellipse at 50% 50%, rgba(255,179,71,0.04) 0%, transparent 70%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=VT323&display=swap"},
		Version: "1.0.0", Source: "builtin"},
	{ID: "psychedelic-freakout", Name: "Psychedelic Freakout", Description: "Mind-melting color cycling chaos, not for the faint of heart", Author: "roboticus", Swatch: "#ff00ff",
		Variables: map[string]string{
			"--bg": "#0a0014", "--surface": "#1a0028", "--surface-2": "#2a0042",
			"--accent": "#ff00ff", "--text": "#ff88ff", "--muted": "#cc66cc",
			"--border": "#660066", "--highlight": "#00ffff", "--secondary": "#ffff00",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "css", Value: "linear-gradient(135deg, rgba(255,0,255,0.05) 0%, rgba(0,255,255,0.05) 33%, rgba(255,255,0,0.05) 66%, rgba(255,0,128,0.05) 100%)"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Bungee+Shade&display=swap"},
		Version: "1.0.0", Source: "builtin"},
}

var catalogThemes = []ThemeManifest{
	{ID: "parchment", Name: "Parchment", Description: "Warm parchment tones with elegant serif typography feel", Author: "Roboticus", Swatch: "#d4a574",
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
	{ID: "midnight-ocean", Name: "Midnight Ocean", Description: "Deep navy depths with teal accents and wave-inspired separators", Author: "Roboticus", Swatch: "#0d9488",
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
	{ID: "solarized-dark", Name: "Solarized Dark", Description: "Ethan Schoonover's precision-engineered dark palette for low-fatigue reading", Author: "Roboticus", Swatch: "#268bd2",
		Variables: map[string]string{
			"--bg": "#002b36", "--surface": "#073642", "--surface-2": "#0a4050",
			"--accent": "#268bd2", "--text": "#93a1a1", "--muted": "#657b83",
			"--border": "#2aa198",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "dracula", Name: "Dracula", Description: "The beloved dark theme with purple, pink, and green highlights", Author: "Roboticus", Swatch: "#bd93f9",
		Variables: map[string]string{
			"--bg": "#282a36", "--surface": "#2d303e", "--surface-2": "#343746",
			"--accent": "#bd93f9", "--text": "#f8f8f2", "--muted": "#6272a4",
			"--border":          "#44475a",
			"--theme-scrollbar": "rgba(189,147,249,0.25)",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "nord", Name: "Nord", Description: "Arctic blue-gray palette inspired by the cold beauty of the Nordic wilderness", Author: "Roboticus", Swatch: "#88c0d0",
		Variables: map[string]string{
			"--bg": "#2e3440", "--surface": "#3b4252", "--surface-2": "#434c5e",
			"--accent": "#88c0d0", "--text": "#eceff4", "--muted": "#81a1c1",
			"--border": "#4c566a",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "psychedelic-freakout-marble", Name: "Psychedelic Freakout Marble", Description: "Optional upgrade for Psychedelic Freakout with a packaged liquid-marble background texture", Author: "Roboticus", Swatch: "#ff00ff",
		Variables: map[string]string{
			"--bg": "#14061d", "--surface": "#270d38", "--surface-2": "#3a1553",
			"--accent": "#ff4ff8", "--text": "#fff4a8", "--muted": "#8fffe5",
			"--border": "#ff8ef2", "--highlight": "#00ffcc", "--secondary": "#ffff00",
		},
		Textures: map[string]ThemeTexture{
			"body": {Kind: "bundled", Value: "psychedelic-freakout-marble/body.jpg"},
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Bungee+Shade&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "solarized-cyan", Name: "Solarized Cyan", Description: "Solarized variant with cyan accent and noise texture", Author: "Roboticus", Swatch: "#2aa198",
		Variables: map[string]string{
			"--bg": "#002b36", "--surface": "#073642", "--surface-2": "#0a4050",
			"--accent": "#2aa198", "--text": "#839496", "--muted": "#657b83",
			"--border": "#586e75", "--highlight": "#b58900", "--secondary": "#268bd2",
		},
		Fonts:   []string{"https://fonts.googleapis.com/css2?family=Source+Code+Pro:wght@400;600&display=swap"},
		Version: "1.0.0", Source: "catalog"},
	{ID: "cyberpunk", Name: "Cyberpunk", Description: "Neon-soaked dystopian interface with scanline overlay", Author: "Roboticus", Swatch: "#ff2a6d",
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
	{ID: "minimal", Name: "Minimal", Description: "High-contrast grayscale with no distractions, accessibility focused", Author: "Roboticus", Swatch: "#ffffff",
		Variables: map[string]string{
			"--bg": "#1a1a1a", "--surface": "#2a2a2a", "--surface-2": "#333333",
			"--accent": "#ffffff", "--text": "#cccccc", "--muted": "#888888",
			"--border": "#444444", "--highlight": "#e0e0e0", "--secondary": "#999999",
		},
		Version: "1.0.0", Source: "catalog"},
	{ID: "tokyo-night", Name: "Tokyo Night", Description: "Neon-soaked night palette inspired by Tokyo's glowing skyline", Author: "Roboticus", Swatch: "#7aa2f7",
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
	{ID: "ancient-castle", Name: "Ancient Castle", Description: "Dark medieval fortress with stone and iron, for the keeper of secrets", Author: "Roboticus", Swatch: "#8b7355",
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
