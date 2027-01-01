package routes

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/memorystate"
	"roboticus/internal/pipeline"
)

// GetWorkingMemory returns all working memory entries.
func GetWorkingMemory(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := memorystate.ReadWorking(r.Context(), store, "", 100)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query working memory")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

// GetSessionWorkingMemory returns working memory for a specific session.
func GetSessionWorkingMemory(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		sessionID := chi.URLParam(r, "session_id")
		data, err := memorystate.ReadWorking(r.Context(), store, sessionID, 100)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query session working memory")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

// GetEpisodicMemory returns episodic memory entries.
func GetEpisodicMemory(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := memorystate.ReadEpisodic(r.Context(), store, 100)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query episodic memory")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

// GetSemanticMemory returns all semantic memory.
func GetSemanticMemory(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		data, err := memorystate.ReadSemantic(r.Context(), store, "", 200)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query semantic memory")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

// GetSemanticMemoryByCategory returns semantic memory filtered by category.
func GetSemanticMemoryByCategory(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		category := chi.URLParam(r, "category")
		limit := parseIntParam(r, "limit", 100)
		data, err := memorystate.ReadSemantic(r.Context(), store, category, limit)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query semantic memory by category")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

// IngestKnowledge inserts a knowledge entry into semantic memory.
func IngestKnowledge(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Content  string `json:"content"`
			Category string `json:"category"`
			Key      string `json:"key"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if req.Content == "" || req.Category == "" || req.Key == "" {
			writeError(w, http.StatusBadRequest, "content, category, and key are required")
			return
		}
		id := db.NewID()
		memRepo := db.NewMemoryRepository(store)
		if err := memRepo.StoreSemantic(r.Context(), id, req.Category, req.Key, req.Content, 1.0); err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusCreated, map[string]string{"id": id, "status": "ingested"})
	}
}

// SearchMemory searches across memory tiers using FTS5 or LIKE fallback.
func SearchMemory(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query().Get("q")
		if query == "" {
			writeError(w, http.StatusBadRequest, "query parameter 'q' is required")
			return
		}
		data, err := memorystate.Search(r.Context(), store, query, 20)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to search memory")
			return
		}
		writeJSON(w, http.StatusOK, data)
	}
}

// TriggerConsolidation runs memory curation on demand. The route keeps the
// legacy "consolidate" path for compatibility; consolidation is now a sub-phase
// of the broader memory curation lifecycle.
func TriggerConsolidation(store *db.Store, cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		force, _ := strconv.ParseBool(r.URL.Query().Get("force"))
		opts := pipeline.ConsolidationOpts{}
		if cfg != nil {
			opts.Retention = &cfg.Memory.Retention
			opts.FactExtraction = cfg.Memory.FactExtraction
			opts.EpisodeSummary = cfg.Memory.EpisodeSummary
			opts.PrincipalNames = cfg.Memory.PrincipalNames
			opts.FactDurability = cfg.Memory.FactDurability
			opts.CorrectionCapture = cfg.Memory.CorrectionCapture
			opts.SourceExtraction = cfg.Memory.SourceExtraction
			opts.Inspiration = cfg.Memory.Inspiration
			opts.Review = cfg.Memory.Review
			opts.Curation = cfg.Memory.Curation
		}
		report := pipeline.RunMemoryConsolidation(r.Context(), store, force, opts)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":        true,
			"operation": "memory_curation",
			"report": map[string]any{
				"indexed":             report.Indexed,
				"images_described":    report.ImagesDescribed,
				"facts_extracted":     report.FactsExtracted,
				"source_facts":        report.SourceFactsExtracted,
				"reviews_expired":     report.ReviewsExpired,
				"entities_typed":      report.EntitiesTyped,
				"episodes_summarized": report.EpisodesSummarized,
				"facts_decided":       report.FactsDecided,
				"lessons_captured":    report.LessonsCaptured,
				"replies_retired":     report.RepliesRetired,
				"deduped":             report.Deduped,
				"promoted":            report.Promoted,
				"confidence_decayed":  report.ConfidenceDecayed,
				"importance_decayed":  report.ImportanceDecayed,
				"pruned":              report.Pruned,
				"orphaned":            report.Orphaned,
				"phases":              report.Phases,
			},
		})
	}
}
