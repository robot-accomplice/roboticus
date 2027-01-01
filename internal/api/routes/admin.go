package routes

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/agentstate"
	"roboticus/internal/breakerview"
	"roboticus/internal/channelstate"
	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/llm"
	"roboticus/internal/providerview"
)

// --- Models ---

// RunRoutingEval runs the model routing evaluation against the default corpus
// and returns the results as JSON.
func RunRoutingEval(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		router := llmSvc.Router()
		if router == nil {
			writeError(w, http.StatusServiceUnavailable, "router not configured")
			return
		}
		corpus := llm.DefaultEvalCorpus()
		result := llm.RunEval(router, corpus)
		writeJSON(w, http.StatusOK, result)
	}
}

// GetAvailableModels returns configured LLM providers.
func GetAvailableModels(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, providerview.ReadAvailableModels(llmSvc))
	}
}

// --- Channels ---

// GetChannelsStatus returns channel adapter status as an array matching the
// Rust dashboard's expected shape: [{name, connected, last_error, ...}].
func GetChannelsStatus(cfg *core.Config, ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, channelstate.Channels(cfg, ks))
	}
}

// GetDeadLetters returns dead letter queue entries.
func GetDeadLetters(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.NewRouteQueries(store).ListDeadLetters(r.Context(), 50)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query dead letters")
			return
		}
		defer func() { _ = rows.Close() }()

		rq := db.NewRouteQueries(store)
		var entries []map[string]any
		for rows.Next() {
			var id, channel, recipient, content string
			var nextRetryAt, createdAt int64
			var errMsg *string
			var attempts, maxAttempts int64
			if err := rows.Scan(&id, &channel, &recipient, &content, &errMsg, &attempts, &maxAttempts, &nextRetryAt, &createdAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read dead letter row")
				return
			}
			e := map[string]any{
				"id": id, "channel": channel, "recipient": recipient,
				"content": content, "attempts": attempts, "max_attempts": maxAttempts,
				"next_retry_at": db.EpochMsText(&nextRetryAt), "created_at": db.EpochMsText(&createdAt),
				"repair_actions": []string{"replay", "discard", "quarantine"},
			}
			if errMsg != nil {
				e["error"] = *errMsg
			}
			entries = append(entries, e)
		}
		if entries == nil {
			entries = []map[string]any{}
		}
		count, oldest, err := rq.DeadLetterSummary(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to summarize dead letters")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"dead_letters":      entries,
			"count":             count,
			"oldest_created_at": oldest,
		})
	}
}

// --- Config ---

// GetConfigStatus returns the current config application status.
// Reports the server start time as last_applied, since config is loaded at startup.
func GetConfigStatus() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"status":       "applied",
			"last_applied": processStartTime.UTC().Format(time.RFC3339),
		})
	}
}

// --- Keystore ---

// KeystoreStatus returns whether any provider keys are stored in the encrypted keystore.
func KeystoreStatus(ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, configstate.ReadKeystoreStatus(ks))
	}
}

// KeystoreUnlock reports the real keystore lock state. A locked keystore returns 409 Conflict, as in
// Rust, because it cannot be unlocked in place.
func KeystoreUnlock(ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		resp, err := configstate.KeystoreUnlockResult(ks)
		if err != nil {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, resp)
	}
}

// --- Subagent Retirement ---

// subagentRetirementJSON is the wire shape of one retirement candidate or retired subagent.
func subagentRetirementJSON(c db.SubagentRetirementCandidate) map[string]any {
	m := map[string]any{
		"id": c.ID, "name": c.Name, "model": c.Model, "role": c.Role,
		"created_at": c.CreatedAt, "last_used_at": c.LastUsedAt,
		"reason": db.SubagentRetirementReason,
	}
	if c.DisplayName != nil {
		m["display_name"] = *c.DisplayName
	}
	return m
}

// SubagentRetirementCandidates lists enabled subagents with no real use (session or delegation)
// in db.SubagentRetirementDays. It previews exactly what RetireUnusedSubagents would retire.
func SubagentRetirementCandidates(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		cs, err := db.ListSubagentRetirementCandidates(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query retirement candidates")
			return
		}
		candidates := make([]map[string]any, 0, len(cs))
		for _, c := range cs {
			candidates = append(candidates, subagentRetirementJSON(c))
		}
		writeJSON(w, http.StatusOK, map[string]any{"candidates": candidates})
	}
}

// RetireUnusedSubagents disables every current retirement candidate and records one
// subagent_retirements audit row per agent. It does not delete.
func RetireUnusedSubagents(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rs, err := db.RetireUnusedSubagents(r.Context(), store, "api")
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		agents := make([]map[string]any, 0, len(rs))
		for _, c := range rs {
			agents = append(agents, subagentRetirementJSON(c))
		}
		writeJSON(w, http.StatusOK, map[string]any{"retired": len(rs), "agents": agents})
	}
}

// GetConfig returns the current configuration, enriched with key status per provider.
func GetConfig(cfg *core.Config, ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, configstate.ReadConfigView(cfg, ks))
	}
}

// GetCapabilities returns agent capabilities.
func GetCapabilities() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, configstate.ReadCapabilities())
	}
}

// --- Circuit Breaker ---

// BreakerStatus returns circuit breaker status for all providers with a summary note.
func BreakerStatus(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, breakerview.ReadStatus(llmSvc))
	}
}

// BreakerReset resets a provider's circuit breaker.
func BreakerReset(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provider := chi.URLParam(r, "provider")
		if err := llmSvc.ResetBreaker(provider); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset", "provider": provider})
	}
}

// BreakerForceOpen force-opens a provider's circuit breaker.
// Unlike normal open, this is only cleared by an explicit Reset call.
func BreakerForceOpen(llmSvc *llm.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		provider := chi.URLParam(r, "provider")
		if err := llmSvc.ForceOpenBreaker(provider); err != nil {
			writeError(w, http.StatusNotFound, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "force_opened", "provider": provider})
	}
}

// MemoryHealth returns per-tier counts and stale/active breakdowns.
func MemoryHealth(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		rq := db.NewRouteQueries(store)

		workingCount, err := rq.CountWorkingMemory(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query working memory health")
			return
		}
		workingStale, err := rq.CountWorkingMemoryStale(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query working memory staleness")
			return
		}

		episodicCount, err := rq.CountEpisodicMemory(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query episodic memory health")
			return
		}
		episodicStale, err := rq.CountEpisodicMemoryStale(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query episodic memory staleness")
			return
		}

		semanticCount, err := rq.CountSemanticMemory(ctx)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query semantic memory health")
			return
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"working": map[string]any{
				"total":  workingCount,
				"active": workingCount - workingStale,
				"stale":  workingStale,
			},
			"episodic": map[string]any{
				"total":  episodicCount,
				"active": episodicCount - episodicStale,
				"stale":  episodicStale,
			},
			"semantic": map[string]any{
				"total": semanticCount,
			},
		})
	}
}

// ReplayDeadLetter replays a dead letter queue entry by resetting its status for retry.
func ReplayDeadLetter(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		result, err := channelstate.ReplayDeadLetter(r.Context(), store, id)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				writeError(w, http.StatusNotFound, "dead letter entry not found or already replayed")
				return
			}
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, result)
	}
}

// --- Subagents ---

// ListSubagents returns registered subagents.
func ListSubagents(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		payload, err := agentstate.ReadSubagents(r.Context(), store)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, payload)
	}
}

// CreateSubagent registers a new subagent.
func CreateSubagent(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req agentstate.SubagentMutationRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		result, err := agentstate.CreateSubagent(r.Context(), store, req)
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, result)
	}
}

// --- WebSocket Ticket ---

// TicketIssuer creates single-use authentication tickets.
type TicketIssuer interface {
	Issue() string
}

// IssueWSTicket creates a single-use WebSocket auth ticket.
// If no ticket store is wired, returns 501.
func IssueWSTicket(issuer ...TicketIssuer) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if len(issuer) == 0 || issuer[0] == nil {
			writeError(w, http.StatusNotImplemented, "WebSocket ticket store not configured")
			return
		}
		ticket := issuer[0].Issue()
		writeJSON(w, http.StatusOK, map[string]string{"ticket": ticket})
	}
}
