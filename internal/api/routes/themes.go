package routes

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"roboticus/internal/db"
	"roboticus/internal/themestate"
)

type ThemeTexture = themestate.ThemeTexture
type ThemeManifest = themestate.ThemeManifest

func GetThemesList() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, themestate.BuiltinThemes())
	}
}

func installedThemeIDs(store *db.Store) map[string]bool {
	return themestate.InstalledThemeIDs(context.Background(), store)
}

func findThemeByID(store *db.Store, id string) (ThemeManifest, bool) {
	return themestate.FindThemeByID(context.Background(), store, id)
}

func GetThemeCatalog(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"themes": themestate.Catalog(r.Context(), store)})
	}
}

func InstallCatalogTheme(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		theme, err := themestate.InstallCatalogTheme(r.Context(), store, req.ID)
		if errors.Is(err, themestate.ErrInvalidThemeRequest) {
			writeError(w, http.StatusBadRequest, "id required")
			return
		}
		if errors.Is(err, themestate.ErrThemeNotFound) {
			writeError(w, http.StatusNotFound, "theme not found in catalog")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "theme": theme})
	}
}

func UninstallCatalogTheme(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID string `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		err := themestate.UninstallCatalogTheme(r.Context(), store, req.ID)
		if errors.Is(err, themestate.ErrInvalidThemeRequest) {
			writeError(w, http.StatusBadRequest, "id required")
			return
		}
		if errors.Is(err, themestate.ErrBuiltinTheme) {
			writeError(w, http.StatusBadRequest, "cannot uninstall builtin theme")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": req.ID})
	}
}

func GetActiveTheme(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, themestate.ActiveTheme(r.Context(), store))
	}
}

func SetActiveTheme(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ThemeID string `json:"theme_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON")
			return
		}
		err := themestate.SetActiveTheme(r.Context(), store, req.ThemeID)
		if errors.Is(err, themestate.ErrInvalidThemeRequest) {
			writeError(w, http.StatusBadRequest, "theme_id required")
			return
		}
		if errors.Is(err, themestate.ErrThemeNotFound) {
			writeError(w, http.StatusBadRequest, "unknown theme_id")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "theme_id": req.ThemeID})
	}
}
