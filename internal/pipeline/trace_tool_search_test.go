package pipeline

import (
	"testing"

	agenttools "kopos/internal/agent/tools"
)

// The ranking inputs (query text, vector widths, full ranked scores) must reach
// the persisted trace, or a zero-score turn cannot be diagnosed from the record.
func TestAnnotateToolSearchTrace_EmitsRankingInputs(t *testing.T) {
	tr := NewTraceRecorder()
	tr.BeginSpan("tool_pruning")

	AnnotateToolSearchTrace(tr, agenttools.ToolSearchStats{
		Query:           "send it",
		QueryDim:        768,
		DescriptorDims:  []int{128},
		Ranked:          []agenttools.ScoredTool{{Name: "send_email", Score: 0}},
		QueryEmbedError: "sidecar down",
	})

	for _, key := range []string{"query", "query_dim", "descriptor_dims", "ranked", "query_embed_error"} {
		if tr.MetadataValue(TraceNSToolSearch+"."+key) == nil {
			t.Errorf("trace is missing %s.%s", TraceNSToolSearch, key)
		}
	}
}
