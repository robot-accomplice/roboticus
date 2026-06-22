package modelbench

import (
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
)

// Model recommendations by use-case (v1.3.0 E1).
//
// This is a DETERMINISTIC, ROUTING-NEUTRAL projection over already-recorded
// per-(model, intent) aggregates. It does NOT touch the dynamic router; it is a
// static, human-facing decision aid for operators who want to LOCK to a single
// model for a known workload (coding / general-purpose assistant / chat bot).
//
// Precursor finding (documented for reviewers): QualitativeGradeFromFraction
// DERIVES the letter grade from AvgQuality — the "qualitative" grade and the
// quantitative quality score are the same number presented two ways. To avoid
// double-counting, the composite score below uses ONLY quantitative inputs
// (AvgQuality, weighted by intent, plus latency-normalized-lower-is-better).
// The letter grade is carried on each recommendation as a DISPLAY label, never
// as a scoring input.

// UseCase identifies a fixed, documented operator workload profile.
type UseCase int

const (
	// UseCaseCoding — code generation / review / debugging / design. Coding
	// dominant, with ToolUse and Execution as secondary signals; quality
	// weighted far above latency because a wrong program is worse than a slow
	// one.
	UseCaseCoding UseCase = iota
	// UseCaseGeneralAssistant — a general-purpose autonomous assistant. A
	// balanced blend across the agentic intents (Execution, ToolUse,
	// MemoryRecall, Delegation, Introspection); quality leads but latency
	// matters because an assistant is interactive.
	UseCaseGeneralAssistant
	// UseCaseChatBot — conversational chat bot. Conversation dominant; latency
	// weighted heavily because turn-to-turn responsiveness is the product.
	UseCaseChatBot
)

// String returns the canonical use-case label.
func (u UseCase) String() string {
	switch u {
	case UseCaseCoding:
		return "coding"
	case UseCaseGeneralAssistant:
		return "general-assistant"
	case UseCaseChatBot:
		return "chat-bot"
	default:
		return "unknown"
	}
}

// Description returns a one-line operator-facing description of the use-case.
func (u UseCase) Description() string {
	switch u {
	case UseCaseCoding:
		return "code generation, review, and debugging"
	case UseCaseGeneralAssistant:
		return "general-purpose autonomous assistant"
	case UseCaseChatBot:
		return "conversational chat bot"
	default:
		return ""
	}
}

// AllUseCases returns the supported use-cases in display order.
func AllUseCases() []UseCase {
	return []UseCase{UseCaseCoding, UseCaseGeneralAssistant, UseCaseChatBot}
}

// Composite blend weights (quality vs latency). Quality and latency weights for
// a single use-case sum to 1.0. Coding tolerates slowness for correctness;
// chat-bot trades quality for responsiveness; the assistant sits between.
const (
	codingQualityWeight = 0.85
	codingLatencyWeight = 0.15

	assistantQualityWeight = 0.70
	assistantLatencyWeight = 0.30

	chatBotQualityWeight = 0.55
	chatBotLatencyWeight = 0.45
)

// recommendMinCount is the minimum number of recorded observations a model must
// have on EACH of a use-case's key intents to be eligible. Thin-data models are
// excluded so we never recommend a model on one lucky sample.
const recommendMinCount = 2

// recommendMaxPerClass caps how many models are returned per (use-case, class).
const recommendMaxPerClass = 3

// latencyFloorMs guards the latency normalizer against divide-by-near-zero and
// rewards anything at or below the floor equally (sub-second responses are
// indistinguishable to a human operator picking a chat model).
const latencyFloorMs = 250.0

// latencyCeilingMs is the upper anchor for latency normalization: at or above
// this model-attributable average, the latency sub-score is 0. Chosen to span
// the realistic local-model range without letting one very slow outlier
// compress everyone else's spread.
const latencyCeilingMs = 60000.0

// intentWeights returns the FIXED, documented per-intent quality weights for a
// use-case. Weights sum to 1.0 within a use-case. Intents absent from the map
// contribute nothing to that use-case's quality blend.
func intentWeights(useCase UseCase) map[llm.IntentClass]float64 {
	switch useCase {
	case UseCaseCoding:
		// Coding dominant; ToolUse + Execution secondary (a coding agent reads
		// files and runs commands).
		return map[llm.IntentClass]float64{
			llm.IntentCoding:    0.70,
			llm.IntentToolUse:   0.15,
			llm.IntentExecution: 0.15,
		}
	case UseCaseGeneralAssistant:
		// Balanced blend across the agentic intents.
		return map[llm.IntentClass]float64{
			llm.IntentExecution:     0.25,
			llm.IntentToolUse:       0.25,
			llm.IntentMemoryRecall:  0.20,
			llm.IntentDelegation:    0.15,
			llm.IntentIntrospection: 0.15,
		}
	case UseCaseChatBot:
		// Conversation dominant; a little Execution so a chat bot can still act
		// when asked.
		return map[llm.IntentClass]float64{
			llm.IntentConversation: 0.85,
			llm.IntentExecution:    0.15,
		}
	default:
		return nil
	}
}

// keyIntents returns the intents that gate min-evidence eligibility for a
// use-case: the dominant intent(s) that MUST have data, not every contributing
// intent. Requiring data on the dominant intent prevents recommending a model
// that was never exercised on the thing the use-case is about.
func keyIntents(useCase UseCase) []llm.IntentClass {
	switch useCase {
	case UseCaseCoding:
		return []llm.IntentClass{llm.IntentCoding}
	case UseCaseGeneralAssistant:
		return []llm.IntentClass{llm.IntentExecution, llm.IntentToolUse}
	case UseCaseChatBot:
		return []llm.IntentClass{llm.IntentConversation}
	default:
		return nil
	}
}

func qualityLatencyWeights(useCase UseCase) (quality, latency float64) {
	switch useCase {
	case UseCaseCoding:
		return codingQualityWeight, codingLatencyWeight
	case UseCaseGeneralAssistant:
		return assistantQualityWeight, assistantLatencyWeight
	case UseCaseChatBot:
		return chatBotQualityWeight, chatBotLatencyWeight
	default:
		return 1.0, 0.0
	}
}

// modelAggregate collapses a model's per-intent scorecard rows into the lookups
// the ranking engine needs.
type modelAggregate struct {
	model     string
	quality   map[llm.IntentClass]float64
	latencyMs map[llm.IntentClass]int64
	count     map[llm.IntentClass]int
}

// Recommendation is one ranked model suggestion for a (use-case, class).
type Recommendation struct {
	Model           string  `json:"model"`
	Composite       float64 `json:"composite"`        // 0.0-1.0 blended score
	WeightedQuality float64 `json:"weighted_quality"` // intent-weighted AvgQuality, 0.0-1.0
	AvgLatencyMs    int64   `json:"avg_latency_ms"`   // intent-weighted model-attributable latency
	Grade           string  `json:"grade"`            // DISPLAY label derived from WeightedQuality
	IsLocal         bool    `json:"is_local"`
}

// UseCaseRecommendation holds the local and cloud picks for one use-case.
// Empty slices are honest: a (use-case, class) with no qualifying model returns
// no recommendations rather than a fabricated pick.
type UseCaseRecommendation struct {
	UseCase UseCase          `json:"use_case"`
	Local   []Recommendation `json:"local"`
	Cloud   []Recommendation `json:"cloud"`
}

// RecommendModelsByUseCase ranks recorded models into up to recommendMaxPerClass
// LOCAL and recommendMaxPerClass CLOUD recommendations per use-case. The ranking
// is fully deterministic: same scorecard + config in, same recommendations out.
func RecommendModelsByUseCase(entries []db.ExerciseScorecardEntry, cfg *core.Config) []UseCaseRecommendation {
	aggregates := aggregateByModel(entries)

	out := make([]UseCaseRecommendation, 0, len(AllUseCases()))
	for _, useCase := range AllUseCases() {
		rec := UseCaseRecommendation{UseCase: useCase}
		for _, agg := range aggregates {
			scored, ok := scoreModel(agg, useCase)
			if !ok {
				continue
			}
			scored.IsLocal = llm.ExerciseModelIsLocal(cfg, agg.model)
			if scored.IsLocal {
				rec.Local = append(rec.Local, scored)
			} else {
				rec.Cloud = append(rec.Cloud, scored)
			}
		}
		rec.Local = topRecommendations(rec.Local)
		rec.Cloud = topRecommendations(rec.Cloud)
		out = append(out, rec)
	}
	return out
}

func aggregateByModel(entries []db.ExerciseScorecardEntry) []modelAggregate {
	byModel := make(map[string]*modelAggregate)
	for _, entry := range entries {
		model := strings.TrimSpace(entry.Model)
		if model == "" || entry.Count <= 0 {
			continue
		}
		intent := llm.ParseIntentClass(entry.IntentClass)
		if !llm.IsValidIntentClass(intent) || !strings.EqualFold(intent.String(), strings.TrimSpace(entry.IntentClass)) {
			// Skip rows whose intent label is not a canonical class; a silent
			// EXECUTION fallback would corrupt weighting.
			continue
		}
		agg := byModel[model]
		if agg == nil {
			agg = &modelAggregate{
				model:     model,
				quality:   make(map[llm.IntentClass]float64),
				latencyMs: make(map[llm.IntentClass]int64),
				count:     make(map[llm.IntentClass]int),
			}
			byModel[model] = agg
		}
		agg.quality[intent] = entry.AvgQuality
		agg.latencyMs[intent] = entry.AvgLatencyMs
		agg.count[intent] = entry.Count
	}

	out := make([]modelAggregate, 0, len(byModel))
	for _, agg := range byModel {
		out = append(out, *agg)
	}
	return out
}

// scoreModel computes a model's composite score for a use-case, or reports
// ineligible (ok=false) when it fails the min-evidence threshold on the
// use-case's key intents.
func scoreModel(agg modelAggregate, useCase UseCase) (Recommendation, bool) {
	for _, key := range keyIntents(useCase) {
		if agg.count[key] < recommendMinCount {
			return Recommendation{}, false
		}
	}

	weights := intentWeights(useCase)
	var weightedQuality, weightSum float64
	var latencyNumer, latencyDenom float64
	for intent, weight := range weights {
		q, ok := agg.quality[intent]
		if !ok || agg.count[intent] <= 0 {
			continue
		}
		weightedQuality += weight * q
		weightSum += weight
		latencyNumer += weight * float64(agg.latencyMs[intent])
		latencyDenom += weight
	}
	if weightSum == 0 || latencyDenom == 0 {
		return Recommendation{}, false
	}
	// Renormalize over the intents that actually had data so a model missing a
	// secondary intent is not unfairly penalized to near-zero.
	weightedQuality /= weightSum
	avgLatencyMs := latencyNumer / latencyDenom

	qualityWeight, latencyWeight := qualityLatencyWeights(useCase)
	composite := qualityWeight*weightedQuality + latencyWeight*normalizeLatency(avgLatencyMs)

	return Recommendation{
		Model:           agg.model,
		Composite:       composite,
		WeightedQuality: weightedQuality,
		AvgLatencyMs:    int64(avgLatencyMs),
		Grade:           QualitativeGradeFromFraction(weightedQuality),
	}, true
}

// normalizeLatency maps a model-attributable average latency to a 0.0-1.0
// lower-is-better sub-score: at or below the floor -> 1.0, at or above the
// ceiling -> 0.0, linear between.
func normalizeLatency(ms float64) float64 {
	if ms <= latencyFloorMs {
		return 1.0
	}
	if ms >= latencyCeilingMs {
		return 0.0
	}
	return 1.0 - (ms-latencyFloorMs)/(latencyCeilingMs-latencyFloorMs)
}

// topRecommendations sorts by composite (desc) with deterministic tiebreakers
// and caps the slice at recommendMaxPerClass.
func topRecommendations(recs []Recommendation) []Recommendation {
	sort.SliceStable(recs, func(i, j int) bool {
		if recs[i].Composite != recs[j].Composite {
			return recs[i].Composite > recs[j].Composite
		}
		if recs[i].WeightedQuality != recs[j].WeightedQuality {
			return recs[i].WeightedQuality > recs[j].WeightedQuality
		}
		return recs[i].Model < recs[j].Model
	})
	if len(recs) > recommendMaxPerClass {
		recs = recs[:recommendMaxPerClass]
	}
	return recs
}
