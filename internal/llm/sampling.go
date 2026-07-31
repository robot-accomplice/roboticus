package llm

import "github.com/rs/zerolog/log"

// DeterministicTemperature is the single value the framework uses when a call must
// be reproducible: classification, grading, reranking, constrained tool-calling and
// connectivity probes. It exists so that intent is declared once instead of being
// re-derived as a bare 0.0 literal at every call site.
//
// Before this constant there were five independent spellings of the same intent
// (chat_sidecar's &zero, llm_reranker's ptrFloat(0), littlelamb's file-local const,
// selfknowledge_grader's package var, keystore_verify's &temp), none of them shared
// and none of them checked against what the target model actually accepts.
const DeterministicTemperature = 0.0

// conformSamplingParameters clamps a request's temperature to the only value the
// target model accepts, when that model declares such a constraint.
//
// WHY THIS EXISTS. Wanting deterministic sampling and being ALLOWED it are different
// facts, and the framework previously conflated them. Measured 2026-07-31 against
// https://api.moonshot.ai/v1 with a per-token key: kimi-k2.5, kimi-k2.6,
// kimi-k2.7-code and kimi-k3 reject any temperature but 1 with HTTP 400
// ("invalid temperature: only 1 is allowed for this model"), while moonshot-v1-8k,
// -32k and -auto on the same provider accept 0. So a caller asking for determinism
// against a Kimi model produced a hard failure before a token was generated.
//
// WHY HERE. prepareRequest is the one point every format passes through
// (openai-compatible, anthropic, google, openai-responses), and it already enforces
// content capabilities at exactly this point. Conforming here protects every caller;
// patching the five call sites would have left the hazard live for the sixth.
//
// An undeclared model is left exactly as the caller asked. That is deliberate: the
// framework must not guess a constraint for a model nobody has vetted, because a
// wrong guess is a false claim of compatibility. It fails loudly at the provider
// instead, and the remedy is to declare the model.
func (c *Client) conformSamplingParameters(req *Request) {
	if c == nil || c.provider == nil || req == nil || req.Temperature == nil {
		return
	}
	fixed, declared := c.provider.Behavior.FixedTemperatureFor(req.Model)
	if !declared {
		return
	}
	requested := *req.Temperature
	if requested == fixed {
		return
	}
	conformed := fixed
	req.Temperature = &conformed
	log.Debug().
		Str("provider", c.provider.Name).
		Str("model", req.Model).
		Float64("requested_temperature", requested).
		Float64("conformed_temperature", fixed).
		Msg("temperature conformed to the only value this model accepts")
}
