package routes

import (
	"encoding/json"
	"net/http"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

// ConfigApplyRequest is the request body for applying a config section.
type ConfigApplyRequest struct {
	Section string         `json:"section"`
	Values  map[string]any `json:"values"`
}

// ConfigApplyResponse is the response body for config apply.
type ConfigApplyResponse struct {
	Applied bool   `json:"applied"`
	Section string `json:"section"`
	Message string `json:"message"`
}

// ConfigApply applies a config section's values through the same TOML
// round-trip logic as UpdateConfig: load, merge, validate, write.
func ConfigApply(cfg *core.Config, store *db.Store, configPaths ...string) http.HandlerFunc {
	configPath := ""
	if len(configPaths) > 0 {
		configPath = configPaths[0]
	}
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
			return
		}

		var req ConfigApplyRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid request body"})
			return
		}

		if req.Section == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "section is required"})
			return
		}

		_, err := core.ApplyConfigSectionAtPath(r.Context(), store, configPath, req.Section, req.Values, core.ConfigPatchOptions{
			ConfirmUnsafe: unsafeConfigConfirmed(r),
		})
		if err != nil {
			if authorityErr, ok := core.IsAuthorityConfigChangeError(err); ok {
				writeJSON(w, http.StatusForbidden, authorityConfigRejectedPayload(authorityErr.Warnings))
				return
			}
			if unsafeErr, ok := core.IsUnsafeConfigChangeError(err); ok {
				writeJSON(w, http.StatusConflict, unsafeConfigConfirmationPayload(unsafeErr.Warnings))
				return
			}
			errMsg := err.Error()
			status := http.StatusInternalServerError
			if _, ok := core.IsInvalidConfigSectionError(err); ok {
				status = http.StatusBadRequest
			} else if _, ok := core.IsConfigValidationError(err); ok {
				status = http.StatusBadRequest
			}
			writeJSON(w, status, ConfigApplyResponse{
				Applied: false, Section: req.Section, Message: errMsg,
			})
			return
		}

		writeJSON(w, http.StatusOK, ConfigApplyResponse{
			Applied: true, Section: req.Section, Message: "config section applied",
		})
	}
}
