package llm

import "testing"

// A bundled llama.cpp response carries a timings object. BOTH halves must survive the parse:
// the prefill half (cache_n/prompt_n/prompt_ms) answers prefix-cache reuse, and the decode half
// (predicted_n/predicted_ms/predicted_per_second) is the only REPORTED generation rate in the
// system. Parsing one and dropping the other is what made the scorecard unreadable: a rate taken
// over total latency reads under 1 tok/s for a model that decodes at 20.
func TestParseRuntimeTimings_KeepsBothPhases(t *testing.T) {
	local := []byte(`{"id":"chatcmpl-1","model":"local","choices":[{"message":{"content":"ok"}}],` +
		`"usage":{"prompt_tokens":4396,"completion_tokens":8},` +
		`"timings":{"cache_n":3447,"prompt_n":949,"prompt_ms":11748.085,"prompt_per_second":80.78,` +
		`"predicted_n":8,"predicted_ms":400.0,"predicted_per_second":20.0}}`)

	got, ok := ParseRuntimeTimings(local)
	if !ok {
		t.Fatalf("local response: ok=false, want true")
	}
	if got.CacheN != 3447 || got.PromptN != 949 || got.PromptMs != 11748.085 || got.PromptPerSecond != 80.78 {
		t.Errorf("prefill half: got %+v", got)
	}
	if got.PredictedN != 8 || got.PredictedMs != 400.0 || got.PredictedPerSecond != 20.0 {
		t.Errorf("decode half: got %+v", got)
	}
}

// Absent is not zero. A provider that reports no timings must leave ok=false so no caller can
// mistake "the runtime did not say" for "the runtime said zero" and display an estimate as a
// measurement.
func TestParseRuntimeTimings_AbsentIsNotZero(t *testing.T) {
	cases := map[string][]byte{
		"cloud response, no timings object": []byte(`{"id":"chatcmpl-2","model":"gpt-4o-mini",` +
			`"choices":[{"message":{"content":"hi"}}],"usage":{"prompt_tokens":10,"completion_tokens":3}}`),
		"nil input":       nil,
		"malformed input": []byte("not json"),
	}
	for name, raw := range cases {
		if _, ok := ParseRuntimeTimings(raw); ok {
			t.Errorf("%s: ok=true, want false", name)
		}
	}
}

// The decode rate and the prefill cost must reach Response, not stop at the parser. They were
// parsed and then dropped at this boundary, which is why the benchmark had no measured rate to
// show at all.
func TestUnmarshalOpenAIResponse_CarriesRuntimeTimings(t *testing.T) {
	c := &Client{provider: &Provider{Format: FormatOpenAI}}
	raw := []byte(`{"id":"chatcmpl-1","model":"local","choices":[{"message":{"content":"ok"},` +
		`"finish_reason":"stop"}],"usage":{"prompt_tokens":949,"completion_tokens":8},` +
		`"timings":{"prompt_n":949,"prompt_ms":11748.085,"predicted_per_second":20.0}}`)

	resp, err := c.unmarshalOpenAIResponse(raw)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.DecodeTokensPerSec != 20.0 {
		t.Errorf("DecodeTokensPerSec = %v, want 20.0", resp.DecodeTokensPerSec)
	}
	if resp.PrefillMs != 11748.085 || resp.PrefillTokens != 949 {
		t.Errorf("prefill = (%v ms, %d tokens), want (11748.085, 949)", resp.PrefillMs, resp.PrefillTokens)
	}
}
