// Package turnanalysis wires a recorded turn's persisted state to the pipeline's analysis core.
//
// It exists so internal/turnstate does not import internal/pipeline. turnstate is a PERSISTENCE
// PROJECTION: having it call up into the agent pipeline inverted the layering, and the code said
// so itself ("the persistence package only reads the recorded turn state and delegates") while
// doing the delegating anyway. The read and the inference are separate jobs; this package is the
// composition seam that joins them, mirroring internal/mailruntime and internal/browserruntime.
//
// Analyze moved here unchanged and lost nothing by moving: it never used a turnstate helper --
// it read through db.RouteQueries directly -- so it was only ever housed in turnstate, not built
// on it.
package turnanalysis

import (
	"context"
	"database/sql"
	"errors"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/turnstate"
)

// AnalysisResult is the pipeline's turn-analysis result, re-exported so callers of Analyze need
// not import pipeline themselves.
type AnalysisResult = pipeline.AnalysisResult

// ErrNotFound is returned when the turn does not exist. Aliased from turnstate so callers keep
// matching on one sentinel.
var ErrNotFound = turnstate.ErrNotFound

func Analyze(ctx context.Context, store *db.Store, llmSvc *llm.Service, turnID string) (AnalysisResult, error) {
	if store == nil {
		return AnalysisResult{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return AnalysisResult{}, ErrNotFound
	}

	rq := db.NewRouteQueries(store)
	row := rq.GetTurnForAnalysis(ctx, turnID)
	var model string
	var tokIn, tokOut int64
	var cost float64
	if err := row.Scan(&model, &tokIn, &tokOut, &cost); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return AnalysisResult{}, ErrNotFound
		}
		return AnalysisResult{}, err
	}

	var cached int
	_ = rq.TurnCachedFlag(ctx, turnID).Scan(&cached)

	var toolCount, toolFails int64
	_ = rq.ToolCallCountsForTurn(ctx, turnID).Scan(&toolCount, &toolFails)

	var tokenBudget, sysTok, memTok, histTok, histDepth int64
	var complexLevel string
	_ = rq.GetContextSnapshotForAnalysis(ctx, turnID).
		Scan(&tokenBudget, &sysTok, &memTok, &histTok, &histDepth, &complexLevel)

	td := &pipeline.TurnData{
		TurnID:             turnID,
		TokenBudget:        tokenBudget,
		SystemPromptTokens: sysTok,
		MemoryTokens:       memTok,
		HistoryTokens:      histTok,
		HistoryDepth:       histDepth,
		ComplexityLevel:    complexLevel,
		Model:              model,
		Cost:               cost,
		TokensIn:           tokIn,
		TokensOut:          tokOut,
		ToolCallCount:      toolCount,
		ToolFailureCount:   toolFails,
		Cached:             cached == 1,
	}

	// Inference orchestration lives in the pipeline layer; the persistence
	// package only reads the recorded turn state and delegates. A typed-nil
	// *llm.Service must be passed as a true nil interface so the heuristic-only
	// path is taken when no model is available.
	var completer pipeline.TurnAnalysisLLM
	if llmSvc != nil {
		completer = llmSvc
	}
	return pipeline.AnalyzeRecordedTurn(ctx, td, completer), nil
}
