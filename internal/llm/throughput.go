package llm

// Throughput reporting for one exercised prompt.
//
// WHY THERE IS NO ESTIMATOR HERE ANY MORE. This file used to derive a rate from the response
// text (4 characters per token) divided by TOTAL model latency. That number folded prompt
// evaluation into generation by construction, so the benchmark's TOK/S column read 0.0 to 2.8
// for a 12B q4 model that generates at roughly 20 tok/s. A measurement that is wrong in the
// same direction every time is worse than no measurement: it was used to compare models.
//
// The runtime reports both phases itself. These resolvers only CHOOSE where the reported
// numbers come from; they never derive one. Zero means the runtime did not report.

// reportedDecodeTokensPerSec is the generation rate for this dispatch.
//
// PromptDispatch.DecodeTokensPerSec is set by senders that call the provider directly. The
// pipeline sender cannot set it: the rate is recorded per attempt as a turn diagnostic event
// and reaches us only through PhaseTimings. Preferring the direct field keeps the direct path
// exact; the fallback is what makes the benchmark path report anything at all.
func reportedDecodeTokensPerSec(d PromptDispatch) float64 {
	if d.DecodeTokensPerSec > 0 {
		return d.DecodeTokensPerSec
	}
	if d.PhaseTimings != nil {
		return d.PhaseTimings.DecodeTokensPerSec
	}
	return 0
}

// reportedPrefillMs is the wall time the runtime spent evaluating the prompt, summed over this
// turn's attempts. It answers the question the decode rate cannot: where the latency went.
func reportedPrefillMs(d PromptDispatch) float64 {
	if d.PhaseTimings != nil {
		return d.PhaseTimings.PrefillMs
	}
	return 0
}
