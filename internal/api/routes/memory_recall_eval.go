package routes

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	agentmemory "kopos/internal/agent/memory"
	"kopos/internal/core"
	"kopos/internal/pipeline"
)

// recallEvalDefaultBudget is the memory budget a turn gets (memory.Config.TotalTokenBudget at boot).
const recallEvalDefaultBudget = 2048

// RecallCurvePath is where each recall evaluation is appended: one JSON line per run, the
// learning curve of the dreaming plan. It is instance data, never part of the repository.
func RecallCurvePath(cfg *core.Config) string {
	return filepath.Join(core.InstanceDir(cfg), "eval", "recall-curve.jsonl")
}

// RecallEvaluation asks each case through the retrieval a turn uses, appends the score to the
// recall curve, and returns it. Retrieval only reads memory.
func RecallEvaluation(retriever pipeline.MemoryRetriever, cfg *core.Config) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if retriever == nil {
			writeError(w, http.StatusServiceUnavailable, "memory retrieval is not running")
			return
		}
		var body struct {
			Cases  []agentmemory.RecallCase `json:"cases"`
			Budget int                      `json:"budget_tokens"`
			Record *bool                    `json:"record"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Cases) == 0 {
			writeError(w, http.StatusBadRequest, "body must be {\"cases\": [{\"id\",\"query\",\"expect\"}...]}")
			return
		}
		if body.Budget <= 0 {
			body.Budget = recallEvalDefaultBudget
		}
		score := agentmemory.EvaluateRecall(r.Context(), retriever, agentmemory.RecallEvalSession, body.Cases, body.Budget)
		out := map[string]any{"score": score}
		if body.Record == nil || *body.Record {
			path := RecallCurvePath(cfg)
			if err := appendJSONLine(path, score); err != nil {
				// The score is still worth returning; say plainly that the curve did not get it.
				out["record_error"] = err.Error()
			} else {
				out["recorded_to"] = path
			}
		}
		writeJSON(w, http.StatusOK, out)
	}
}

func appendJSONLine(path string, v any) error {
	line, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
