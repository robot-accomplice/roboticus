package routes

import (
	"encoding/json"
	"errors"
	"net/http"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/plugin"
	"roboticus/internal/pluginstate"
)

// InstallPlugin installs a plugin into the configured plugin directory and, when
// a live registry is available, loads it into the running daemon immediately.
func InstallPlugin(cfg *core.Config, reg *plugin.Registry, tools pluginstate.ToolSurfaceSyncer, ec *llm.EmbeddingClient) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Name         string `json:"name"`
			Content      string `json:"content"`
			SourcePath   string `json:"source_path"`
			SourceURL    string `json:"source_url"`
			SourceSubdir string `json:"source_subdir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		var (
			result pluginstate.InstallResult
			err    error
		)
		if req.Content == "" && req.SourcePath == "" && req.SourceURL == "" {
			result, err = pluginstate.InstallCatalogPlugin(r.Context(), cfg, reg, tools, ec, req.Name)
		} else {
			result, err = pluginstate.InstallPlugin(r.Context(), cfg, reg, tools, ec, pluginstate.InstallRequest{
				Name:         req.Name,
				Content:      req.Content,
				SourcePath:   req.SourcePath,
				SourceURL:    req.SourceURL,
				SourceSubdir: req.SourceSubdir,
			})
		}
		switch {
		case err == nil:
			writeJSON(w, http.StatusCreated, result)
		case errors.Is(err, pluginstate.ErrInvalidInstallRequest):
			writeError(w, http.StatusBadRequest, err.Error())
		case errors.Is(err, pluginstate.ErrPluginAlreadyExists):
			writeError(w, http.StatusConflict, err.Error())
		case reg != nil:
			writeError(w, http.StatusBadRequest, err.Error())
		default:
			writeError(w, http.StatusInternalServerError, err.Error())
		}
	}
}
