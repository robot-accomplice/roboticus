package compaction

import (
	"strings"

	"roboticus/internal/llm"
)

// span is one classified slice of a message's content.
type span struct {
	text  string
	wheat bool // true => contains a load-bearing token; preserved verbatim.
}

// classifyMessage splits a message's content into sentence-level spans and marks
// each as WHEAT or CHAFF using the single-source floor (llm.IsLoadBearingToken /
// llm.ContainsQuantitativeFact). A span is wheat if it carries any load-bearing
// token (count, ID, path, $amount, version) — the same predicate every other
// lossy compression site in the repo consults — so the definition of "wheat" is
// centralized, not reinvented here.
//
// Sentence granularity is deliberate: it lets a chaff sentence next to a wheat
// sentence be compressed independently, which is the precise failure the old
// ladder hit — it either dropped the whole span (losing the count) or kept the
// whole message (no reduction). Wheat spans are preserved verbatim; chaff spans
// are routed to the chaff pass.
func classifyMessage(content string) []span {
	sentences := splitSpans(content)
	spans := make([]span, 0, len(sentences))
	for _, s := range sentences {
		if strings.TrimSpace(s) == "" {
			continue
		}
		spans = append(spans, span{
			text:  s,
			wheat: llm.ContainsQuantitativeFact(s),
		})
	}
	return spans
}

// splitSpans splits text into sentence spans at ./!/? boundaries (followed by
// whitespace or end), preserving the trailing remainder. This mirrors the
// sentence segmentation already used by the agent-layer extractor so behavior is
// consistent across compaction sites.
func splitSpans(text string) []string {
	var spans []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '.' || text[i] == '!' || text[i] == '?' {
			if i+1 >= len(text) || text[i+1] == ' ' || text[i+1] == '\n' || text[i+1] == '\t' {
				s := strings.TrimSpace(text[start : i+1])
				if s != "" {
					spans = append(spans, s)
				}
				start = i + 1
			}
		}
	}
	if start < len(text) {
		if s := strings.TrimSpace(text[start:]); s != "" {
			spans = append(spans, s)
		}
	}
	return spans
}
