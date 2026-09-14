package routes

import (
	"net/http"

	"kopos/internal/configstate"
	"kopos/internal/core"
)

type SchemaField = configstate.SchemaField

// GetConfigSchema returns a JSON schema derived from the Config struct.
func GetConfigSchema(cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, configstate.BuildSchema(cfg))
	}
}
