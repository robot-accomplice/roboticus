// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"strings"

	"roboticus/internal/db"
)

// BaselinePriorLabel marks any surfaced CommonIntentBaselines/CommonModelBaselines
// value as an UNCALIBRATED cold-start prior, not measured through-framework
// performance (F1). The numbers in CommonIntentBaselines are hand-guessed
// estimates (some CODING priors are admitted folklore); they seed the router's
// cold start and the `models baseline` display, so every display surface must
// flag them as guesses. Real measured quality comes only from the
// ExerciseScorecard after a through-framework run. Operators regenerate priors
// from that recorded evidence via DeriveIntentBaselinesFromScorecard.
const BaselinePriorLabel = "uncalibrated cold-start prior"

// ModelBaseline holds pre-computed scores for a common model across all 6
// metascore axes. Retained for display purposes (e.g., `models baseline` output).
type ModelBaseline struct {
	Model        string
	Efficacy     float64 // quality / correctness
	Cost         float64 // normalized cost (0 = free, 1 = expensive)
	Availability float64 // typically 1.0 for healthy providers
	Locality     float64 // 1.0 = local, 0.0 = cloud
	Confidence   float64 // observation count penalty (starts low)
	Speed        float64 // latency-based speed score
}

// IntentBaseline is a single (model, intent_class) → quality score tuple.
// Matches the Rust COMMON_MODEL_BASELINES format for per-intent seeding.
type IntentBaseline struct {
	Model       string
	IntentClass string
	Quality     float64
}

// CommonIntentBaselines provides cold-start per-(model, intent_class) quality
// estimates. These are seeded into the IntentQualityTracker at startup so the
// metascore router has differentiated priors instead of a flat 0.5 default.
// Matches Rust's exercise::COMMON_MODEL_BASELINES.
var CommonIntentBaselines = []IntentBaseline{
	// GPT-4o-mini: good at simple tasks, weaker on complex delegation
	{Model: "openai/gpt-4o-mini", IntentClass: "EXECUTION", Quality: 0.70},
	{Model: "openai/gpt-4o-mini", IntentClass: "DELEGATION", Quality: 0.50},
	{Model: "openai/gpt-4o-mini", IntentClass: "INTROSPECTION", Quality: 0.65},
	{Model: "openai/gpt-4o-mini", IntentClass: "CONVERSATION", Quality: 0.80},
	{Model: "openai/gpt-4o-mini", IntentClass: "MEMORY_RECALL", Quality: 0.65},
	{Model: "openai/gpt-4o-mini", IntentClass: "TOOL_USE", Quality: 0.60},
	// GPT-4o: strong across the board
	{Model: "openai/gpt-4o", IntentClass: "EXECUTION", Quality: 0.85},
	{Model: "openai/gpt-4o", IntentClass: "DELEGATION", Quality: 0.80},
	{Model: "openai/gpt-4o", IntentClass: "INTROSPECTION", Quality: 0.80},
	{Model: "openai/gpt-4o", IntentClass: "CONVERSATION", Quality: 0.90},
	{Model: "openai/gpt-4o", IntentClass: "MEMORY_RECALL", Quality: 0.80},
	{Model: "openai/gpt-4o", IntentClass: "TOOL_USE", Quality: 0.85},
	// Claude Sonnet: very strong at complex tasks
	{Model: "anthropic/claude-sonnet", IntentClass: "EXECUTION", Quality: 0.85},
	{Model: "anthropic/claude-sonnet", IntentClass: "DELEGATION", Quality: 0.85},
	{Model: "anthropic/claude-sonnet", IntentClass: "INTROSPECTION", Quality: 0.80},
	{Model: "anthropic/claude-sonnet", IntentClass: "CONVERSATION", Quality: 0.90},
	{Model: "anthropic/claude-sonnet", IntentClass: "MEMORY_RECALL", Quality: 0.85},
	{Model: "anthropic/claude-sonnet", IntentClass: "TOOL_USE", Quality: 0.90},
	// Qwen 2.5 32B: solid local model
	{Model: "ollama/qwen2.5:32b", IntentClass: "EXECUTION", Quality: 0.75},
	{Model: "ollama/qwen2.5:32b", IntentClass: "DELEGATION", Quality: 0.60},
	{Model: "ollama/qwen2.5:32b", IntentClass: "INTROSPECTION", Quality: 0.70},
	{Model: "ollama/qwen2.5:32b", IntentClass: "CONVERSATION", Quality: 0.75},
	{Model: "ollama/qwen2.5:32b", IntentClass: "MEMORY_RECALL", Quality: 0.55},
	{Model: "ollama/qwen2.5:32b", IntentClass: "TOOL_USE", Quality: 0.65},
	// Qwen 3.5 35B: capable local model
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "EXECUTION", Quality: 0.70},
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "DELEGATION", Quality: 0.55},
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "INTROSPECTION", Quality: 0.65},
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "CONVERSATION", Quality: 0.70},
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "MEMORY_RECALL", Quality: 0.50},
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "TOOL_USE", Quality: 0.55},
	// Gemma 3 13B: lightweight local — weak tool selection
	{Model: "ollama/gemma3:13b", IntentClass: "EXECUTION", Quality: 0.60},
	{Model: "ollama/gemma3:13b", IntentClass: "DELEGATION", Quality: 0.40},
	{Model: "ollama/gemma3:13b", IntentClass: "INTROSPECTION", Quality: 0.55},
	{Model: "ollama/gemma3:13b", IntentClass: "CONVERSATION", Quality: 0.65},
	{Model: "ollama/gemma3:13b", IntentClass: "MEMORY_RECALL", Quality: 0.30},
	{Model: "ollama/gemma3:13b", IntentClass: "TOOL_USE", Quality: 0.35},
	// Mixtral 8x7B: good reasoning, moderate tool use
	{Model: "ollama/mixtral:8x7b", IntentClass: "EXECUTION", Quality: 0.65},
	{Model: "ollama/mixtral:8x7b", IntentClass: "DELEGATION", Quality: 0.50},
	{Model: "ollama/mixtral:8x7b", IntentClass: "INTROSPECTION", Quality: 0.60},
	{Model: "ollama/mixtral:8x7b", IntentClass: "CONVERSATION", Quality: 0.70},
	{Model: "ollama/mixtral:8x7b", IntentClass: "MEMORY_RECALL", Quality: 0.45},
	{Model: "ollama/mixtral:8x7b", IntentClass: "TOOL_USE", Quality: 0.50},
	// Kimi K2: capable cloud model — good at tool calls, memory recall proven
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "EXECUTION", Quality: 0.75},
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "DELEGATION", Quality: 0.60},
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "INTROSPECTION", Quality: 0.65},
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "CONVERSATION", Quality: 0.75},
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "MEMORY_RECALL", Quality: 0.70},
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "TOOL_USE", Quality: 0.70},
	// Gemma 4: primary local model — confabulates instead of calling tools
	{Model: "ollama/gemma4", IntentClass: "EXECUTION", Quality: 0.65},
	{Model: "ollama/gemma4", IntentClass: "DELEGATION", Quality: 0.45},
	{Model: "ollama/gemma4", IntentClass: "INTROSPECTION", Quality: 0.60},
	{Model: "ollama/gemma4", IntentClass: "CONVERSATION", Quality: 0.70},
	{Model: "ollama/gemma4", IntentClass: "MEMORY_RECALL", Quality: 0.25},
	{Model: "ollama/gemma4", IntentClass: "TOOL_USE", Quality: 0.30},

	// ── CODING priors (v1.0.6+) ──────────────────────────────────────
	// Conservative cold-start estimates per model. These are PRIORS,
	// not measurements — the router's per-turn observations overwrite
	// them as real data accrues. Calibrated against each model's
	// publicly-known strength on coding benchmarks (HumanEval,
	// MBPP-style tasks), scaled to the 0-1 range the metascore uses.
	// Unknown local models (including TurboQuant variants) inherit
	// the flat-0.5 default so their first baseline run is genuinely
	// exploratory, not biased by a guessed prior.
	{Model: "openai/gpt-4o-mini", IntentClass: "CODING", Quality: 0.70},
	{Model: "openai/gpt-4o", IntentClass: "CODING", Quality: 0.85},
	{Model: "anthropic/claude-sonnet", IntentClass: "CODING", Quality: 0.90},
	{Model: "ollama/qwen2.5:32b", IntentClass: "CODING", Quality: 0.70},
	{Model: "ollama/qwen3.5:35b-a3b", IntentClass: "CODING", Quality: 0.65},
	{Model: "ollama/gemma3:13b", IntentClass: "CODING", Quality: 0.45},
	{Model: "ollama/mixtral:8x7b", IntentClass: "CODING", Quality: 0.60},
	{Model: "moonshot/kimi-k2-turbo-preview", IntentClass: "CODING", Quality: 0.75},
	{Model: "ollama/gemma4", IntentClass: "CODING", Quality: 0.55},
}

// CommonModelBaselines provides the legacy 6-axis view for display purposes.
// Derived from CommonIntentBaselines by averaging intent-class quality scores.
var CommonModelBaselines = buildLegacyBaselines()

// BaselineQualityInfo holds aggregated quality data for a model from baselines.
type BaselineQualityInfo struct {
	Known       bool               // true if model has baseline data
	AvgQuality  float64            // average across all intent classes
	ByIntent    map[string]float64 // per-intent quality scores
	BestIntent  string             // intent class with highest quality
	WorstIntent string             // intent class with lowest quality
}

// bareModelName strips the provider prefix from a model spec, returning the
// model after the LAST '/' (e.g. "ollama/gemma3:13b" -> "gemma3:13b",
// "openrouter/anthropic/claude" -> "claude"). Shared by every baseline lookup so
// they agree: LookupBaselineQuality previously used strings.Index (first '/') and
// disagreed with the LastIndex-based lookups on a provider/org/model spec.
func bareModelName(model string) string {
	if idx := strings.LastIndex(model, "/"); idx >= 0 {
		return model[idx+1:]
	}
	return model
}

// LookupBaselineQuality returns aggregated quality info for a model from
// CommonIntentBaselines. Tries exact match first, then bare model name
// (without provider prefix). Returns Known=false if no baseline data exists.
func LookupBaselineQuality(model string) BaselineQualityInfo {
	byIntent := make(map[string]float64)
	for _, b := range CommonIntentBaselines {
		if b.Model == model {
			byIntent[b.IntentClass] = b.Quality
		}
	}
	// Fallback: try bare model name (strip provider prefix).
	if len(byIntent) == 0 {
		bare := bareModelName(model)
		for _, b := range CommonIntentBaselines {
			if bareModelName(b.Model) == bare {
				byIntent[b.IntentClass] = b.Quality
			}
		}
	}
	if len(byIntent) == 0 {
		return BaselineQualityInfo{Known: false, AvgQuality: 0}
	}

	sum := 0.0
	bestQ, worstQ := 0.0, 1.0
	var bestI, worstI string
	for intent, q := range byIntent {
		sum += q
		if q >= bestQ {
			bestQ = q
			bestI = intent
		}
		if q <= worstQ {
			worstQ = q
			worstI = intent
		}
	}
	return BaselineQualityInfo{
		Known:       true,
		AvgQuality:  sum / float64(len(byIntent)),
		ByIntent:    byIntent,
		BestIntent:  bestI,
		WorstIntent: worstI,
	}
}

// ExerciseResult holds the outcome of a single exercise prompt.

func LookupBaseline(model string) (*ModelBaseline, bool) {
	baselines := CommonModelBaselines

	// Exact match first.
	for i := range baselines {
		if baselines[i].Model == model {
			return &baselines[i], true
		}
	}

	// Strip provider prefix for suffix matching (e.g., "ollama/gemma3:13b" → "gemma3:13b").
	bare := bareModelName(model)
	for i := range baselines {
		if baselines[i].Model == bare {
			return &baselines[i], true
		}
		// Also try stripping provider from the baseline model.
		if bareModelName(baselines[i].Model) == bare {
			return &baselines[i], true
		}
	}

	return nil, false
}

// LookupIntentBaselines returns all per-intent baselines for a model.
// Uses fuzzy matching consistent with LookupBaseline.
func LookupIntentBaselines(model string) []IntentBaseline {
	bare := bareModelName(model)

	var result []IntentBaseline
	for _, ib := range CommonIntentBaselines {
		if ib.Model == model {
			result = append(result, ib)
			continue
		}
		if bareModelName(ib.Model) == bare {
			result = append(result, ib)
		}
	}
	return result
}

// SeedFromBaselines populates the quality tracker with per-model averages from
// the per-intent baselines. Never overwrites real data. Kept for backward compat.
func (qt *QualityTracker) SeedFromBaselines(baselines []ModelBaseline) int {
	seeded := 0
	for _, b := range baselines {
		if qt.HasObservations(b.Model) {
			continue
		}
		qt.Record(b.Model, b.Efficacy)
		seeded++
	}
	return seeded
}

// SeedIntentBaselines populates the IntentQualityTracker with per-(model, intent_class)
// quality scores from CommonIntentBaselines. Matches Rust's seed_from_baselines behavior:
// only seeds cells that have no existing observations.
func (iq *IntentQualityTracker) SeedIntentBaselines(baselines []IntentBaseline) int {
	seeded := 0
	for _, b := range baselines {
		// Check if this (model, intentClass) cell already has observations.
		key := canonicalIntentClassKey(b.Model, b.IntentClass)
		if key.Model == "" || key.IntentClass == "" {
			continue
		}
		iq.mu.RLock()
		rb, exists := iq.intents[key]
		hasData := exists && rb.count > 0
		iq.mu.RUnlock()

		if hasData {
			continue
		}
		quality := b.Quality
		if quality < 0 {
			quality = 0
		}
		if quality > 1 {
			quality = 1
		}
		iq.mu.Lock()
		iq.priors[key] = quality
		iq.mu.Unlock()
		seeded++
	}
	return seeded
}

// DeriveIntentBaselinesFromScorecard snapshots the real through-framework
// ExerciseScorecard into the IntentBaseline shape used for cold-start seeding
// (F1 re-derive seam). After a trustworthy wholesale re-run, the operator can
// regenerate the cold-start priors from MEASURED per-(model, intent) averages
// instead of the hardcoded hand-guesses in CommonIntentBaselines.
//
// This intentionally does NOT mutate CommonIntentBaselines: it returns the
// derived slice so the operator reviews and applies it deliberately (no silent
// in-place edit of the seeding numbers). Rows with no evidence (Count <= 0),
// blank models, or non-canonical intent labels are skipped, and quality is
// clamped to [0,1] so a corrupt aggregate cannot poison a regenerated prior.
func DeriveIntentBaselinesFromScorecard(entries []db.ExerciseScorecardEntry) []IntentBaseline {
	out := make([]IntentBaseline, 0, len(entries))
	for _, e := range entries {
		model := strings.TrimSpace(e.Model)
		if model == "" || e.Count <= 0 {
			continue
		}
		// Only canonical intent classes seed the tracker; a silent fallback
		// would mislabel evidence.
		intent := ParseIntentClass(e.IntentClass)
		if !IsValidIntentClass(intent) || !strings.EqualFold(intent.String(), strings.TrimSpace(e.IntentClass)) {
			continue
		}
		quality := e.AvgQuality
		if quality < 0 {
			quality = 0
		}
		if quality > 1 {
			quality = 1
		}
		out = append(out, IntentBaseline{
			Model:       model,
			IntentClass: intent.String(),
			Quality:     quality,
		})
	}
	return out
}

// buildLegacyBaselines derives 6-axis ModelBaseline entries from CommonIntentBaselines
// by averaging quality scores per model. Non-quality axes are set to sensible defaults
// based on whether the model is local (ollama/) or cloud.
func buildLegacyBaselines() []ModelBaseline {
	type acc struct {
		sum   float64
		count int
	}
	byModel := make(map[string]*acc)
	// Preserve insertion order.
	var order []string
	for _, ib := range CommonIntentBaselines {
		a, ok := byModel[ib.Model]
		if !ok {
			a = &acc{}
			byModel[ib.Model] = a
			order = append(order, ib.Model)
		}
		a.sum += ib.Quality
		a.count++
	}

	result := make([]ModelBaseline, 0, len(order))
	for _, model := range order {
		a := byModel[model]
		avgQ := a.sum / float64(a.count)

		isLocal := strings.HasPrefix(model, "ollama/")
		locality := 0.0
		cost := 0.5
		speed := 0.7
		if isLocal {
			locality = 1.0
			cost = 0.0
			speed = 0.55
		}

		// Strip provider for the Model field to match legacy behavior.
		bare := bareModelName(model)

		result = append(result, ModelBaseline{
			Model:        bare,
			Efficacy:     avgQ,
			Cost:         cost,
			Availability: 1.0,
			Locality:     locality,
			Confidence:   0.3,
			Speed:        speed,
		})
	}
	return result
}
