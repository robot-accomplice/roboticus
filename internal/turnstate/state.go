package turnstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"roboticus/internal/db"
)

var ErrNotFound = errors.New("turn not found")

// TurnDetail is the full turn inspector payload.
type TurnDetail struct {
	TurnID         string              `json:"turn_id"`
	Context        TurnContext         `json:"context"`
	Tools          TurnTools           `json:"tools"`
	Tips           TurnTips            `json:"tips"`
	ModelSelection *TurnModelSelection `json:"model_selection"`
}

// TurnContext is the context-window view of a turn. A turn with neither a
// context snapshot nor a traced footprint carries only the always-present
// fields, so the token counts, source and footprint are omitted there.
type TurnContext struct {
	TurnID             string            `json:"turn_id"`
	SystemTokens       *int64            `json:"system_tokens,omitempty"`
	SystemPromptTokens *int64            `json:"system_prompt_tokens,omitempty"`
	MemoryTokens       *int64            `json:"memory_tokens,omitempty"`
	HistoryTokens      *int64            `json:"history_tokens,omitempty"`
	TotalTokens        *int64            `json:"total_tokens,omitempty"`
	MaxTokens          *int64            `json:"max_tokens,omitempty"`
	TokenBudget        int64             `json:"token_budget"`
	ComplexityLevel    string            `json:"complexity_level"`
	HistoryDepth       int64             `json:"history_depth"`
	Model              string            `json:"model"`
	Snapshot           bool              `json:"snapshot"`
	Source             string            `json:"source,omitempty"`
	Footprint          *ContextFootprint `json:"footprint,omitempty"`
}

// TurnTools lists the tool calls of a turn.
type TurnTools struct {
	ToolCalls []ToolCall `json:"tool_calls"`
}

// ToolCall is one tool_calls row. Nullable columns are omitted when NULL.
type ToolCall struct {
	ID         string  `json:"id"`
	ToolName   string  `json:"tool_name"`
	Input      string  `json:"input"`
	Status     string  `json:"status"`
	CreatedAt  string  `json:"created_at"`
	Output     *string `json:"output,omitempty"`
	DurationMs *int64  `json:"duration_ms,omitempty"`
	SkillName  *string `json:"skill_name,omitempty"`
}

// TurnTips lists token-usage tips for a turn.
type TurnTips struct {
	Tips []Tip `json:"tips"`
}

// Tip is one optimization tip.
type Tip struct {
	Type       string `json:"type"`
	Message    string `json:"message"`
	Severity   string `json:"severity"`
	Suggestion string `json:"suggestion"`
}

// TurnModelSelection is one model_selection_events row. Nullable columns are
// omitted when NULL; candidates is the stored JSON, omitted when it is not
// valid JSON.
type TurnModelSelection struct {
	ID            string          `json:"id"`
	SelectedModel string          `json:"selected_model"`
	Strategy      string          `json:"strategy"`
	PrimaryModel  string          `json:"primary_model"`
	CreatedAt     string          `json:"created_at"`
	OverrideModel *string         `json:"override_model,omitempty"`
	Complexity    *string         `json:"complexity,omitempty"`
	Attribution   *string         `json:"attribution,omitempty"`
	Candidates    json.RawMessage `json:"candidates,omitempty"`
}

func Detail(ctx context.Context, store *db.Store, turnID string) (TurnDetail, error) {
	if store == nil {
		return TurnDetail{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return TurnDetail{}, ErrNotFound
	}

	rq := db.NewRouteQueries(store)
	var model string
	var tokIn, tokOut int64
	var cost float64
	if err := rq.GetTurnForAnalysis(ctx, turnID).Scan(&model, &tokIn, &tokOut, &cost); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TurnDetail{}, ErrNotFound
		}
		return TurnDetail{}, err
	}

	return TurnDetail{
		TurnID:         turnID,
		Context:        readContext(ctx, store, rq, turnID, model),
		Tools:          TurnTools{ToolCalls: readTools(ctx, rq, turnID)},
		Tips:           TurnTips{Tips: buildTokenTips(tokIn, tokOut)},
		ModelSelection: readModelSelection(ctx, rq, turnID),
	}, nil
}

func Context(ctx context.Context, store *db.Store, turnID string) (TurnContext, error) {
	if store == nil {
		return TurnContext{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID = strings.TrimSpace(turnID)
	if turnID == "" {
		return TurnContext{}, ErrNotFound
	}
	rq := db.NewRouteQueries(store)
	row := rq.GetTurnContext(ctx, turnID)
	var complexity, model string
	var budget int64
	var sysTokens, memTokens, histTokens, histDepth *int64
	if err := row.Scan(&complexity, &budget, &sysTokens, &memTokens, &histTokens, &histDepth, &model); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			fallbackModel := ""
			var tokIn, tokOut int64
			var cost float64
			_ = rq.GetTurnForAnalysis(ctx, turnID).Scan(&fallbackModel, &tokIn, &tokOut, &cost)
			if fp, ok := contextFootprintForTurn(ctx, store, turnID); ok {
				return tracedContext(turnID, fallbackModel, fp), nil
			}
			return TurnContext{}, ErrNotFound
		}
		return TurnContext{}, err
	}
	st := derefInt64(sysTokens)
	mt := derefInt64(memTokens)
	ht := derefInt64(histTokens)
	out := contextSnapshot(turnID, complexity, model, budget, st, mt, ht, derefInt64(histDepth))
	fp, ok := contextFootprintForTurn(ctx, store, turnID)
	if !ok {
		fp = legacyContextFootprint(budget, st, mt, ht)
	}
	out.Footprint = &fp
	return out, nil
}

func Tools(ctx context.Context, store *db.Store, turnID string) (TurnTools, error) {
	if store == nil {
		return TurnTools{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return TurnTools{ToolCalls: readTools(ctx, db.NewRouteQueries(store), strings.TrimSpace(turnID))}, nil
}

func Tips(ctx context.Context, store *db.Store, turnID string) (TurnTips, error) {
	if store == nil {
		return TurnTips{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var tokIn, tokOut int64
	var cost float64
	_ = db.NewRouteQueries(store).GetTurnTokens(ctx, strings.TrimSpace(turnID)).Scan(&tokIn, &tokOut, &cost)
	return TurnTips{Tips: buildTokenTips(tokIn, tokOut)}, nil
}

func ModelSelection(ctx context.Context, store *db.Store, turnID string) (TurnModelSelection, error) {
	if store == nil {
		return TurnModelSelection{}, errors.New("turn database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	out := readModelSelection(ctx, db.NewRouteQueries(store), strings.TrimSpace(turnID))
	if out == nil {
		return TurnModelSelection{}, ErrNotFound
	}
	return *out, nil
}

func readTools(ctx context.Context, rq *db.RouteQueries, turnID string) []ToolCall {
	rows, err := rq.GetTurnToolsDetailed(ctx, turnID)
	if err != nil {
		return []ToolCall{}
	}
	defer func() { _ = rows.Close() }()
	calls := make([]ToolCall, 0)
	for rows.Next() {
		var c ToolCall
		if err := rows.Scan(&c.ID, &c.ToolName, &c.Input, &c.Output, &c.Status, &c.DurationMs, &c.SkillName, &c.CreatedAt); err != nil {
			return calls
		}
		calls = append(calls, c)
	}
	return calls
}

func buildTokenTips(tokIn, tokOut int64) []Tip {
	tips := make([]Tip, 0)
	if tokIn > 4000 {
		msg := "High input tokens: consider trimming context window"
		tips = append(tips, Tip{
			Type: "optimization", Message: msg,
			Severity: tipSeverity("optimization"), Suggestion: msg,
		})
	}
	if tokOut > 2000 {
		msg := "High output tokens: consider setting max_tokens"
		tips = append(tips, Tip{
			Type: "optimization", Message: msg,
			Severity: tipSeverity("optimization"), Suggestion: msg,
		})
	}
	return tips
}

func tipSeverity(tipType string) string {
	switch tipType {
	case "error":
		return "error"
	case "warning":
		return "warning"
	default:
		return "info"
	}
}

func readModelSelection(ctx context.Context, rq *db.RouteQueries, turnID string) *TurnModelSelection {
	row := rq.GetTurnModelSelection(ctx, turnID)
	var out TurnModelSelection
	var candidatesJSON *string
	if err := row.Scan(&out.ID, &out.SelectedModel, &out.Strategy, &out.PrimaryModel, &out.OverrideModel,
		&out.Complexity, &candidatesJSON, &out.Attribution, &out.CreatedAt); err != nil {
		return nil
	}
	if candidatesJSON != nil && json.Valid([]byte(*candidatesJSON)) {
		out.Candidates = json.RawMessage(*candidatesJSON)
	}
	return &out
}

func derefInt64(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}
