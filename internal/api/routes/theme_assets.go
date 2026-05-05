package routes

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/themestate"
)

// WriteThemeManifest writes a theme manifest JSON to its directory.
// Delegates to core.WriteThemeManifest to keep filesystem mutation out of the route layer.
func WriteThemeManifest(themeID string, manifest ThemeManifest) error {
	return themestate.WriteThemeManifest(themeID, manifest)
}

// DownloadThemeTextures materializes texture files for a theme.
// Delegates to core.DownloadThemeTextures for filesystem operations.
func DownloadThemeTextures(themeID string, manifest *ThemeManifest) error {
	return themestate.DownloadThemeTextures(themeID, manifest)
}

// ServeThemeTexture serves a texture file from a theme's textures directory.
// Route: GET /api/themes/{id}/textures/{filename}
func ServeThemeTexture() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		themeID := chi.URLParam(r, "id")
		filename := chi.URLParam(r, "filename")

		asset, err := themestate.ResolveTextureAsset(themeID, filename)
		if err != nil {
			http.Error(w, "invalid path", http.StatusBadRequest)
			return
		}
		if asset.Found {
			themestate.ServeTextureAsset(w, r, asset)
			return
		}

		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		http.NotFound(w, r)
	}
}

// ResolveTextureURLs converts file-based texture references to CSS url() values
// that the dashboard can use directly as background-image.
func ResolveTextureURLs(themeID string, textures map[string]ThemeTexture) map[string]ThemeTexture {
	return themestate.ResolveTextureURLs(themeID, textures)
}
