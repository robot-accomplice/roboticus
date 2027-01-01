package routes

import (
	"context"
	"net/http"

	"roboticus/internal/llm"
)

// ProvisionEmbedder triggers a live embedder reprovision: it pulls the local
// embedding model if missing, then hot-swaps the running embedder so the semantic
// tier activates without a daemon restart, returning the resulting tier. It is a
// local-operator control surface, consistent with the other POST /api/models/*
// actions. Returns 503 when reprovisioning is not wired (e.g. tests with no
// daemon) and 502 when the pull/probe fails.
func ProvisionEmbedder(reprovision func(context.Context) (llm.EmbeddingTier, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if reprovision == nil {
			writeError(w, http.StatusServiceUnavailable, "embedder reprovisioning unavailable")
			return
		}
		tier, err := reprovision(r.Context())
		if err != nil {
			writeError(w, http.StatusBadGateway, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"embedding": tier})
	}
}
