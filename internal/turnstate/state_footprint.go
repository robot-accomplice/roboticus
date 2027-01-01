// Code organization: part of package turnstate, split from state.go (~500-line cap).
package turnstate

import (
	"context"
	"encoding/json"
	"sort"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

// ContextFootprint is how a turn's context window was spent, by category.
type ContextFootprint struct {
	TokenBudget     int64                        `json:"token_budget"`
	UsedTokens      int64                        `json:"used_tokens"`
	UnusedTokens    int64                        `json:"unused_tokens"`
	OverheadTokens  int64                        `json:"overhead_tokens"`
	OverheadPct     float64                      `json:"overhead_pct"`
	Categories      map[string]int64             `json:"categories"`
	CategoryDetails map[string][]FootprintDetail `json:"category_details"`
	Segments        []FootprintSegment           `json:"segments"`
	Source          string                       `json:"source"`
}

// FootprintDetail is one attributed item inside a category. Role is nil for
// tools recovered from the routing selection, which carry no role.
type FootprintDetail struct {
	Kind    string  `json:"kind"`
	Role    *string `json:"role,omitempty"`
	Name    string  `json:"name"`
	Tokens  int64   `json:"tokens"`
	Preview string  `json:"preview"`
}

// FootprintSegment is one category in display order.
type FootprintSegment struct {
	Key     string            `json:"key"`
	Label   string            `json:"label"`
	Tokens  int64             `json:"tokens"`
	Percent float64           `json:"percent"`
	Details []FootprintDetail `json:"details"`
}

func readContext(ctx context.Context, store *db.Store, rq *db.RouteQueries, turnID, fallbackModel string) TurnContext {
	row := rq.GetTurnContext(ctx, turnID)
	var complexity, model string
	var budget int64
	var sysTokens, memTokens, histTokens, histDepth *int64
	if err := row.Scan(&complexity, &budget, &sysTokens, &memTokens, &histTokens, &histDepth, &model); err != nil {
		if fp, ok := contextFootprintForTurn(ctx, store, turnID); ok {
			return tracedContext(turnID, fallbackModel, fp)
		}
		return TurnContext{
			TurnID:          turnID,
			Snapshot:        false,
			ComplexityLevel: "unknown",
			TokenBudget:     0,
			HistoryDepth:    0,
			Model:           fallbackModel,
		}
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
	return out
}

// tracedContext is the context view of a turn that has no context snapshot
// but whose pipeline trace recorded a footprint.
func tracedContext(turnID, model string, fp ContextFootprint) TurnContext {
	zero := int64(0)
	used, budget := fp.UsedTokens, fp.TokenBudget
	return TurnContext{
		TurnID:             turnID,
		SystemTokens:       &zero,
		SystemPromptTokens: &zero,
		MemoryTokens:       &zero,
		HistoryTokens:      &zero,
		TotalTokens:        &used,
		MaxTokens:          &budget,
		TokenBudget:        budget,
		ComplexityLevel:    "unknown",
		HistoryDepth:       0,
		Model:              model,
		Snapshot:           false,
		Source:             "pipeline_trace",
		Footprint:          &fp,
	}
}

func contextSnapshot(turnID, complexity, model string, budget, systemTokens, memoryTokens, historyTokens, historyDepth int64) TurnContext {
	total := systemTokens + memoryTokens + historyTokens
	return TurnContext{
		TurnID:             turnID,
		SystemTokens:       &systemTokens,
		SystemPromptTokens: &systemTokens,
		MemoryTokens:       &memoryTokens,
		HistoryTokens:      &historyTokens,
		TotalTokens:        &total,
		MaxTokens:          &budget,
		TokenBudget:        budget,
		ComplexityLevel:    complexity,
		HistoryDepth:       historyDepth,
		Model:              model,
		Snapshot:           true,
		Source:             "context_snapshot",
	}
}

// tracedStage is the minimal shape this package needs out of a persisted pipeline trace's
// stages_json: the metadata bag, and nothing else.
//
// It is declared here rather than importing trace.TraceSpan on purpose. turnstate is a
// PERSISTENCE PROJECTION; depending on the agent pipeline inverts the layering, and it bought
// nothing -- of TraceSpan's four fields this code reads exactly one. Decoding into a narrow local
// struct is the idiomatic Go answer for consuming JSON you did not define: encoding/json ignores
// fields you omit, so this stays correct as TraceSpan grows, and a little copying is better than
// a little dependency.
type tracedStage struct {
	Metadata map[string]any `json:"metadata,omitempty"`
}

func contextFootprintForTurn(ctx context.Context, store *db.Store, turnID string) (ContextFootprint, bool) {
	var stagesJSON string
	err := store.QueryRowContext(ctx,
		`SELECT stages_json FROM pipeline_traces WHERE turn_id = ? ORDER BY created_at DESC LIMIT 1`,
		turnID,
	).Scan(&stagesJSON)
	if err != nil || stagesJSON == "" {
		return ContextFootprint{}, false
	}
	var stages []tracedStage
	if err := json.Unmarshal([]byte(stagesJSON), &stages); err != nil {
		return ContextFootprint{}, false
	}
	for i := len(stages) - 1; i >= 0; i-- {
		meta := stages[i].Metadata
		if len(meta) == 0 {
			continue
		}
		if _, ok := meta["inference.context_footprint.categories"]; !ok {
			continue
		}
		return normalizeContextFootprint(meta), true
	}
	return ContextFootprint{}, false
}

func normalizeContextFootprint(meta map[string]any) ContextFootprint {
	categories := normalizeTokenMap(meta["inference.context_footprint.categories"])
	budget := numberToInt64(meta["inference.context_footprint.token_budget"])
	used := numberToInt64(meta["inference.context_footprint.used_tokens"])
	unused := numberToInt64(meta["inference.context_footprint.unused_tokens"])
	overhead := numberToInt64(meta["inference.context_footprint.overhead_tokens"])
	if budget <= 0 {
		budget = used + unused
	}
	if used <= 0 {
		for key, val := range categories {
			if key != llm.ContextKindUnused {
				used += val
			}
		}
	}
	if unused <= 0 && budget > used {
		unused = budget - used
	}
	if overhead <= 0 {
		overhead = used - categories[llm.ContextKindCurrentUser]
		if overhead < 0 {
			overhead = 0
		}
	}
	details := normalizeFootprintDetails(meta["inference.context_footprint.details"])
	if len(details[llm.ContextKindTools]) == 0 {
		if selected := normalizeStringList(meta["inference.routing.selected_tools"]); len(selected) > 0 {
			for _, name := range selected {
				details[llm.ContextKindTools] = append(details[llm.ContextKindTools], FootprintDetail{
					Kind:    "tool",
					Name:    name,
					Preview: "Selected for this turn; definition token attribution was not captured on this trace span.",
				})
			}
			if _, ok := categories[llm.ContextKindTools]; !ok {
				categories[llm.ContextKindTools] = 0
			}
		}
	}
	return ContextFootprint{
		TokenBudget:     budget,
		UsedTokens:      used,
		UnusedTokens:    unused,
		OverheadTokens:  overhead,
		OverheadPct:     percentOf(overhead, budget),
		Categories:      categories,
		CategoryDetails: details,
		Segments:        footprintSegments(categories, details, budget),
		Source:          "pipeline_trace",
	}
}

func legacyContextFootprint(budget, system, memoryTokens, history int64) ContextFootprint {
	categories := map[string]int64{
		llm.ContextKindSystem:  system,
		llm.ContextKindMemory:  memoryTokens,
		llm.ContextKindHistory: history,
	}
	used := system + memoryTokens + history
	unused := budget - used
	if unused < 0 {
		unused = 0
	}
	categories[llm.ContextKindUnused] = unused
	details := map[string][]FootprintDetail{}
	return ContextFootprint{
		TokenBudget:     budget,
		UsedTokens:      used,
		UnusedTokens:    unused,
		OverheadTokens:  used,
		OverheadPct:     percentOf(used, budget),
		Categories:      categories,
		CategoryDetails: details,
		Segments:        footprintSegments(categories, details, budget),
		Source:          "context_snapshot_legacy",
	}
}

func normalizeTokenMap(v any) map[string]int64 {
	out := make(map[string]int64)
	if m, ok := v.(map[string]any); ok {
		for key, val := range m {
			out[key] = numberToInt64(val)
		}
	}
	return out
}

func normalizeFootprintDetails(v any) map[string][]FootprintDetail {
	out := make(map[string][]FootprintDetail)
	raw, ok := v.(map[string]any)
	if !ok {
		return out
	}
	for key, listAny := range raw {
		list, ok := listAny.([]any)
		if !ok {
			continue
		}
		for _, item := range list {
			itemMap, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role := stringValue(itemMap["role"])
			detail := FootprintDetail{
				Kind:    stringValue(itemMap["kind"]),
				Role:    &role,
				Name:    stringValue(itemMap["name"]),
				Tokens:  numberToInt64(itemMap["tokens"]),
				Preview: stringValue(itemMap["preview"]),
			}
			out[key] = append(out[key], detail)
		}
	}
	return out
}

func normalizeStringList(v any) []string {
	var out []string
	switch list := v.(type) {
	case []string:
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				out = append(out, item)
			}
		}
	case []any:
		for _, item := range list {
			if s := strings.TrimSpace(stringValue(item)); s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func footprintSegments(categories map[string]int64, details map[string][]FootprintDetail, budget int64) []FootprintSegment {
	order := []string{
		llm.ContextKindSystem,
		llm.ContextKindTools,
		llm.ContextKindMemory,
		llm.ContextKindMemoryIndex,
		llm.ContextKindAmbient,
		llm.ContextKindTopicSummary,
		llm.ContextKindHistory,
		llm.ContextKindCurrentUser,
		llm.ContextKindExecutionOverlay,
		llm.ContextKindReflection,
		llm.ContextKindUnused,
	}
	seen := make(map[string]bool)
	segments := make([]FootprintSegment, 0, len(categories))
	for _, key := range order {
		if val, ok := categories[key]; ok {
			segments = append(segments, footprintSegment(key, val, budget, details[key]))
			seen[key] = true
		}
	}
	var rest []string
	for key := range categories {
		if !seen[key] {
			rest = append(rest, key)
		}
	}
	sort.Strings(rest)
	for _, key := range rest {
		segments = append(segments, footprintSegment(key, categories[key], budget, details[key]))
	}
	return segments
}

func footprintSegment(key string, tokens, budget int64, details []FootprintDetail) FootprintSegment {
	if details == nil {
		details = []FootprintDetail{}
	}
	return FootprintSegment{
		Key:     key,
		Label:   footprintLabel(key),
		Tokens:  tokens,
		Percent: percentOf(tokens, budget),
		Details: details,
	}
}

func footprintLabel(key string) string {
	switch key {
	case llm.ContextKindSystem:
		return "System"
	case llm.ContextKindTools:
		return "Tools"
	case llm.ContextKindMemory:
		return "Memory"
	case llm.ContextKindMemoryIndex:
		return "Memory index"
	case llm.ContextKindAmbient:
		return "Ambient"
	case llm.ContextKindTopicSummary:
		return "Topic summary"
	case llm.ContextKindHistory:
		return "History"
	case llm.ContextKindCurrentUser:
		return "Current user"
	case llm.ContextKindExecutionOverlay:
		return "Execution overlay"
	case llm.ContextKindReflection:
		return "Reflection"
	case llm.ContextKindUnused:
		return "Unused"
	default:
		label := strings.ReplaceAll(key, "_", " ")
		if label == "" {
			return "Other"
		}
		return textutil.UpperFirst(label)
	}
}

func percentOf(part, total int64) float64 {
	if total <= 0 {
		return 0
	}
	return float64(part) * 100 / float64(total)
}

func numberToInt64(v any) int64 {
	switch n := v.(type) {
	case int:
		return int64(n)
	case int64:
		return n
	case float64:
		return int64(n)
	case json.Number:
		i, _ := n.Int64()
		return i
	default:
		return 0
	}
}

func stringValue(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
