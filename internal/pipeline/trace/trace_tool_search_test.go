package trace

import (
	"testing"

	agenttools "roboticus/internal/agent/tools"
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

// A persona tool scope narrows the catalog band (KOP-419). The trace must say so, or a
// tool missing from the catalog reads as a ranking failure instead of the manifest's choice.
func TestAnnotateToolSearchTrace_RecordsPersonaCatalogScope(t *testing.T) {
	tr := NewTraceRecorder()
	tr.BeginSpan("tool_pruning")

	AnnotateToolSearchTrace(tr, agenttools.ToolSearchStats{CatalogScoped: true, CatalogSize: 4})

	if got := tr.MetadataValue(TraceNSToolSearch + ".catalog_scoped"); got != true {
		t.Errorf("catalog_scoped = %v, want true", got)
	}
	if got := tr.MetadataValue(TraceNSToolSearch + ".catalog_size"); got != 4 {
		t.Errorf("catalog_size = %v, want 4", got)
	}
}
