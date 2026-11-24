package llm

import "encoding/json"

// RuntimeTimings is the inference runtime's OWN split of one request into prompt evaluation
// (prefill) and token generation (decode).
//
// WHY THIS EXISTS. A rate taken over total latency folds prefill into decode and cannot be
// separated afterwards: a 12B model that prefills 8k tokens and then emits 40 tokens reports
// a sub-1 "tok/s" that describes neither phase. Only the runtime reports the two phases
// apart, so this is the single source of truth for both, and the only input to any prefill
// vs decode question.
//
// llama.cpp emits these as the `timings` object. Providers that do not emit it leave ok=false,
// which keeps the fields ZERO rather than estimated: a measurement that is absent and one that
// is derived must never look alike.
type RuntimeTimings struct {
	CacheN             int     `json:"cache_n"`
	PromptN            int     `json:"prompt_n"`
	PromptMs           float64 `json:"prompt_ms"`
	PromptPerSecond    float64 `json:"prompt_per_second"`
	PredictedN         int     `json:"predicted_n"`
	PredictedMs        float64 `json:"predicted_ms"`
	PredictedPerSecond float64 `json:"predicted_per_second"`
}

// ParseRuntimeTimings extracts the runtime's phase split from a raw completion response.
// It is the ONLY extractor of these fields: the decode rate on the response, the per-attempt
// diagnostic event, and the benchmark scorecard all read the same parse, so the three can
// never disagree about what the runtime said.
func ParseRuntimeTimings(raw []byte) (RuntimeTimings, bool) {
	if len(raw) == 0 {
		return RuntimeTimings{}, false
	}
	var envelope struct {
		Timings *RuntimeTimings `json:"timings"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || envelope.Timings == nil {
		return RuntimeTimings{}, false
	}
	return *envelope.Timings, true
}
