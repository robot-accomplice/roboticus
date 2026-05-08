package routes

import (
	"io"
	"net/http"
	"os"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// GetConfigRaw returns the raw TOML config file content as text/plain.
func GetConfigRaw() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := core.ReadConfigRaw()
		if err != nil {
			if os.IsNotExist(err) {
				writeError(w, http.StatusNotFound, "config file not found")
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		if _, err := w.Write(data); err != nil {
			log.Trace().Err(err).Msg("config_raw: response write failed")
		}
	}
}

// UpdateConfigRaw writes new TOML content to the config file.
func UpdateConfigRaw() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeError(w, http.StatusBadRequest, "failed to read request body")
			return
		}
		if len(body) == 0 {
			writeError(w, http.StatusBadRequest, "empty body")
			return
		}

		writtenPath, err := core.WriteConfigRawWithOptions(body, core.ConfigPatchOptions{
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
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "updated", "path": writtenPath})
	}
}
