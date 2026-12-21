// Code organization: part of package llm, split from exercise.go (~500-line cap).

package llm

import (
	"strings"
	"sync"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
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

// CommonIntentBaselines holds MEASURED per-(model, intent_class) cold-start priors,
// repopulated 2026-06-21 from a through-framework `models exercise` run via
// `models reseed-baselines`. The hand-authored FOLKLORE priors (guessed numbers,
// stale/nonexistent models) were purged 2026-06-19 (operator decision) because
// surfacing guesses as evidence is worse than none; these replace them with real
// measured averages, never guesses. Only funded/reachable models with non-zero
// measured quality ship here — failed/unfunded runs (zero-quality) and
// deployment-specific local provider tags (e.g. ollama) are excluded. The metascore
// router seeds from these and refines via live per-turn observations; `models
// recommend` still surfaces measured ExerciseScorecard evidence. Regenerate after a
// fresh exercise: `kopos models reseed-baselines` (DeriveIntentBaselinesFromScorecard).
var CommonIntentBaselines = []IntentBaseline{
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelCoding, Quality: 0.4100},
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelConversation, Quality: 0.8980},
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelDelegation, Quality: 0.8387},
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelExecution, Quality: 0.8291},
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelIntrospection, Quality: 0.8250},
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelMemoryRecall, Quality: 0.8923},
	{Model: "deepseek/deepseek-v4-flash", IntentClass: intentLabelToolUse, Quality: 0.6266},
	{Model: "deepseek/deepseek-v4-pro", IntentClass: intentLabelCoding, Quality: 1.0000},
	{Model: "deepseek/deepseek-v4-pro", IntentClass: intentLabelConversation, Quality: 0.9550},
	{Model: "deepseek/deepseek-v4-pro", IntentClass: intentLabelExecution, Quality: 0.9550},
	{Model: "deepseek/deepseek-v4-pro", IntentClass: intentLabelIntrospection, Quality: 0.8110},
	{Model: "deepseek/deepseek-v4-pro", IntentClass: intentLabelMemoryRecall, Quality: 0.8830},
	{Model: "deepseek/deepseek-v4-pro", IntentClass: intentLabelToolUse, Quality: 0.8290},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelCoding, Quality: 0.0333},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelConversation, Quality: 0.9298},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelDelegation, Quality: 0.9119},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelExecution, Quality: 0.8500},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelIntrospection, Quality: 0.8690},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelMemoryRecall, Quality: 0.8241},
	{Model: "llama-cpp/phi-4-mini", IntentClass: intentLabelToolUse, Quality: 0.6061},
	{Model: "openrouter/ai21/jamba-large-1.7", IntentClass: intentLabelConversation, Quality: 0.9325},
	{Model: "openrouter/ai21/jamba-large-1.7", IntentClass: intentLabelDelegation, Quality: 0.8350},
	{Model: "openrouter/ai21/jamba-large-1.7", IntentClass: intentLabelExecution, Quality: 0.8350},
	{Model: "openrouter/ai21/jamba-large-1.7", IntentClass: intentLabelMemoryRecall, Quality: 0.9002},
	{Model: "openrouter/ai21/jamba-large-1.7", IntentClass: intentLabelToolUse, Quality: 0.8590},
	{Model: "openrouter/openai/gpt-4o-mini", IntentClass: intentLabelCoding, Quality: 0.9000},
	{Model: "openrouter/openai/gpt-4o-mini", IntentClass: intentLabelConversation, Quality: 0.9437},
	{Model: "openrouter/openai/gpt-4o-mini", IntentClass: intentLabelDelegation, Quality: 0.9550},
	{Model: "openrouter/openai/gpt-4o-mini", IntentClass: intentLabelExecution, Quality: 0.8950},
	{Model: "openrouter/openai/gpt-4o-mini", IntentClass: intentLabelMemoryRecall, Quality: 0.7990},
	{Model: "openrouter/openai/gpt-4o-mini", IntentClass: intentLabelToolUse, Quality: 0.6490},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelCoding, Quality: 0.4100},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelConversation, Quality: 0.9344},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelDelegation, Quality: 0.9205},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelExecution, Quality: 0.8380},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelIntrospection, Quality: 0.8160},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelMemoryRecall, Quality: 0.8005},
	{Model: "moonshot/kimi-k2.6", IntentClass: intentLabelToolUse, Quality: 0.6327},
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
	// A baseline measured under a DIFFERENT grading regime is not evidence about this
	// build's models -- it is a number produced by a grader that no longer exists. Using
	// one is worse than having none: an absent prior falls back to the neutral no-evidence
	// default, whereas a stale prior actively misroutes with the authority of a measurement.
	// Concretely, the shipped CODING numbers were produced by the grader v1.6.0 REPAIRED --
	// the one that scored correct file-written code near zero -- so the bundled local model
	// carried a 0.0333 coding prior while any model with no data at all got 0.5.
	if !baselineRegimeCurrent() {
		return BaselineQualityInfo{Known: false, AvgQuality: 0}
	}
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
	// BASELINE-1: apply the SAME regime guard LookupBaselineQuality enforces. CommonModelBaselines is
	// derived from CommonIntentBaselines (buildLegacyBaselines), so when the shipped priors were
	// measured under a grading regime this build no longer runs, they describe a grader that no longer
	// exists. Returning them here fed `models report` stale v1.5.x numbers with the authority of a
	// measurement -- the exact harm the guard on the quality path prevents. No prior beats a stale one.
	if !baselineRegimeCurrent() {
		return nil, false
	}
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
	// BASELINE-1: same regime guard as LookupBaselineQuality / LookupBaseline. A stale-regime prior is
	// worse than none, so refuse rather than hand back numbers from a grader this build does not run.
	if !baselineRegimeCurrent() {
		return nil
	}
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

// ExerciseGradingRegime identifies the grading semantics THIS build measures with. Bump it
// whenever a change alters what a given response would score -- the coding oracle, the
// artifact-vs-chat decision, tool-use grounding, the answer-grounding cap. A baseline carries
// the regime it was measured under, and a prior from any other regime is refused (see
// LookupBaselineQuality), so a grader change can never silently keep shipping the previous
// grader's numbers as though they described this build.
const ExerciseGradingRegime = "v1.6.0-coding-oracle+ledger-toolgrounding"

// CommonIntentBaselinesRegime is the regime the numbers in CommonIntentBaselines were actually
// measured under. It is DELIBERATELY not equal to ExerciseGradingRegime: those values date from
// 2026-06-21 and v1.6.0 rewrote both the CODING grader (execution oracle, written-artifact
// grading, import resolution) and the TOOL_USE grader (ledger grounding, answer-grounding cap).
// They therefore describe a grader this release removed, and are refused as priors until a fresh
// measurement replaces them.
//
// TO REGENERATE: run `kopos models exercise` on a funded host, then
// `kopos models reseed-baselines`, replace CommonIntentBaselines with its output, and set
// this constant to ExerciseGradingRegime in the same commit. Updating the numbers without
// updating this constant leaves them refused; updating this constant without re-measuring
// re-introduces exactly the defect it exists to prevent.
const CommonIntentBaselinesRegime = "v1.5.x-pre-coding-oracle"

var staleBaselineWarnOnce sync.Once

// warnStaleBaselineRegime reports the refusal ONCE. Loud, because the symptom otherwise is
// silence: models simply route as though they had no measured history, with nothing saying why.
// baselineRegimeCurrent reports whether the shipped priors were measured under the grading regime
// this build runs. When false, EVERY baseline read site must refuse the priors (return no-evidence)
// rather than hand back numbers from a grader that no longer exists -- the single gate all three
// lookups (LookupBaselineQuality, LookupBaseline, LookupIntentBaselines) share so they cannot drift.
// It warns once so a stale-regime build says so loudly instead of silently serving folklore.
func baselineRegimeCurrent() bool {
	if CommonIntentBaselinesRegime != ExerciseGradingRegime {
		warnStaleBaselineRegime()
		return false
	}
	return true
}

func warnStaleBaselineRegime() {
	staleBaselineWarnOnce.Do(func() {
		log.Warn().
			Str("baseline_regime", CommonIntentBaselinesRegime).
			Str("current_regime", ExerciseGradingRegime).
			Msg("shipped exercise baselines were measured under an older grading regime and are being IGNORED as router priors; models fall back to the neutral no-evidence prior. Re-run `models exercise` + `models reseed-baselines` to restore measured priors")
	})
}
