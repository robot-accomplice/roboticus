package routes

import (
	"net/http"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/themestate"
)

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
