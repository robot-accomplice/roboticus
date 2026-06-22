package compaction

import (
	"context"
	"strings"
)

// ChaffSummarizer is the narrow, injected interface for the OPTIONAL cheap-model
// chaff pass. It is only ever handed CHAFF prose (spans the deterministic spine
// has already proven carry no load-bearing token) and asked to compress it. The
// model NEVER decides what is wheat, so a bad, empty, or hostile output cannot
// drop a load-bearing fact — the structural spine plus the fact-preservation
// proof guarantee that independently of this interface's behavior.
type ChaffSummarizer interface {
	// Summarize compresses chaff prose. Returning "" is valid (drop the chaff).
	Summarize(ctx context.Context, chaff string) (string, error)
}

// chaffWordKeep is the number of leading words retained by the deterministic
// chaff reduction used when no ChaffSummarizer is injected. Chaff is filler by
// definition, so a short lead is enough to keep the digest readable without a
// model round-trip.
const chaffWordKeep = 4

// reduceChaff compresses a chaff span. With a summarizer it delegates (and falls
// back to deterministic reduction on error or empty result so a failing model
// never enlarges the digest or stalls the pipeline). With nil it performs a
// deterministic, model-free reduction: keep the first few words and drop the
// rest. Either way the output is treated as untrusted — the proof re-checks it.
func reduceChaff(ctx context.Context, s ChaffSummarizer, chaff string) string {
	trimmed := strings.TrimSpace(chaff)
	if trimmed == "" {
		return ""
	}
	if s != nil {
		out, err := s.Summarize(ctx, trimmed)
		if err == nil {
			if r := strings.TrimSpace(out); r != "" {
				return r
			}
			// Empty result is a deliberate "drop"; honor it.
			return ""
		}
		// On error, fall through to deterministic reduction (fail-safe, not
		// fail-loud here: chaff is non-load-bearing by construction and the
		// proof still guards every fact downstream).
	}
	return deterministicChaffReduce(trimmed)
}

// deterministicChaffReduce keeps the first chaffWordKeep words verbatim.
func deterministicChaffReduce(chaff string) string {
	fields := strings.Fields(chaff)
	if len(fields) <= chaffWordKeep {
		return chaff
	}
	return strings.Join(fields[:chaffWordKeep], " ")
}
