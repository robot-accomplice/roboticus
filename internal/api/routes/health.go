package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	buildversion "roboticus/internal/version"
)

// healthStoreProbeTimeout bounds the store readiness probe inside /api/health. Short on purpose:
// the endpoint must stay answerable even when the store is the thing that is wedged.
const healthStoreProbeTimeout = 2 * time.Second

// Health returns the health check endpoint handler.
func Health(store *db.Store, llmSvc *llm.Service, cfg ...*core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		providers := []map[string]any{}
		if llmSvc != nil {
			for _, p := range llmSvc.Status() {
				providers = append(providers, map[string]any{
					"name":         p.Name,
					"state":        p.State,
					"health_state": p.HealthState,
					"evidence":     p.Evidence,
					"reason":       p.Reason,
					"format":       p.Format,
					"is_local":     p.IsLocal,
				})
			}
		}

		agentName := "roboticus"
		if len(cfg) > 0 && cfg[0] != nil && cfg[0].Agent.Name != "" {
			agentName = cfg[0].Agent.Name
		}

		models := map[string]any{
			"primary":   "",
			"fallbacks": []string{},
		}
		if len(cfg) > 0 && cfg[0] != nil {
			models["primary"] = cfg[0].Models.Primary
			if cfg[0].Models.Fallback != nil {
				models["fallbacks"] = cfg[0].Models.Fallback
			}
		}

		// Derive serving capability instead of asserting it. This field was the literal "ok" and
		// reported green throughout a total outage of the chat path; see assessServing.
		var snapshot []llm.ProviderStatus
		if llmSvc != nil {
			snapshot = llmSvc.Status()
		}
		var effective *core.Config
		if len(cfg) > 0 {
			effective = cfg[0]
		}
		// Ask the STORE whether a turn could actually be recorded, not just the providers.
		//
		// A nil store is left unassessed on purpose. Production always wires one
		// (server_routes.go passes state.Store), so nil means "not constructed" -- an unknown, not a
		// proven failure -- and this file's own rule is that an unknown must not masquerade as a
		// diagnosis in either direction. An OPEN store that cannot answer is different: that is
		// proof, and it degrades the report.
		//
		// The probe is bounded: /api/health is polled, and a hung store must degrade the report
		// rather than hang the endpoint whose whole job is to reveal the hang.
		var storeErr error
		if store != nil {
			readyCtx, cancel := context.WithTimeout(r.Context(), healthStoreProbeTimeout)
			storeErr = store.Ready(readyCtx)
			cancel()
		}
		serving := assessServing(snapshot, effective, storeErr)

		resp := map[string]any{
			"status":                serving.Status,
			"can_serve_completions": serving.CanServeCompletions,
			"uptime":                time.Since(processStartTime).String(),
			"uptime_seconds":        time.Since(processStartTime).Seconds(),
			"version":               buildversion.Version,
			"agent":                 agentName,
			"go":                    runtime.Version(),
			"providers":             providers,
			"models":                models,
		}
		if serving.Reason != "" {
			resp["degraded_reason"] = serving.Reason
		}

		writeJSON(w, http.StatusOK, resp)
	}
}

// AgentCard returns the A2A agent discovery card.
func AgentCard() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		card := map[string]any{
			"name":        "roboticus",
			"description": "Autonomous AI agent runtime",
			"url":         "https://github.com/roboticus",
			"version":     buildversion.Version,
			"capabilities": []string{
				"chat",
				"tool-use",
				"multi-model",
				"memory",
			},
		}
		writeJSON(w, http.StatusOK, card)
	}
}

// GetLogs returns recent log entries from the ring buffer.
// Accepts ?lines=100&level=error query parameters.
func GetLogs() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Log buffer is set via SetLogBuffer; if not set, return empty.
		bufMu.RLock()
		buf := logBuf
		bufMu.RUnlock()

		if buf == nil {
			writeJSON(w, http.StatusOK, map[string]any{
				"logs": []any{},
				"note": "log capture not configured",
			})
			return
		}

		lines := 100
		if v := r.URL.Query().Get("lines"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				lines = n
			}
		}
		level := r.URL.Query().Get("level")
		entries := buf(lines, level)
		writeJSON(w, http.StatusOK, map[string]any{"logs": entries})
	}
}

// logBuf holds a function reference to the log ring buffer's Tail method.
// This avoids importing the api package into routes (circular import).
var (
	bufMu  sync.RWMutex
	logBuf func(int, string) []any
)

// SetLogBuffer registers the log buffer's tail function for the GetLogs handler.
func SetLogBuffer(tailFn func(int, string) []any) {
	bufMu.Lock()
	logBuf = tailFn
	bufMu.Unlock()
}

// writeJSON is a helper to write JSON responses.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError writes an RFC 9457 Problem Details response. Unexpected server
// faults are masked, but controlled operational unavailability remains
// actionable so local dashboards and CLI callers can distinguish a tripped
// provider breaker from a daemon crash.
func writeError(w http.ResponseWriter, status int, msg string) {
	if status >= 500 && status != http.StatusServiceUnavailable && status != http.StatusBadGateway {
		log.Warn().Str("error", msg).Int("status", status).Msg("internal server error")
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type":   "about:blank",
			"title":  http.StatusText(status),
			"status": status,
			"detail": "internal error",
		})
		return
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   "about:blank",
		"title":  http.StatusText(status),
		"status": status,
		"detail": controlledErrorDetail(status, msg),
	})
}

func controlledErrorDetail(status int, msg string) string {
	if status != http.StatusBadGateway {
		return msg
	}
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "invalid_request") ||
		strings.Contains(lower, "invalid request") ||
		strings.Contains(lower, "returned 400") ||
		strings.Contains(lower, "returned 422") {
		return "provider request rejected as invalid_request; see logs for provider response"
	}
	return msg
}
