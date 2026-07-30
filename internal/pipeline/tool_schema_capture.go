package pipeline

import (
	"encoding/json"

	"roboticus/internal/llm"
)

// Bounded-capture caps for the per-turn TOOL-SCHEMA instrumentation, mirroring the assembled-prompt
// caps in assembled_prompt_capture.go and piggybacking on the same per-turn turn_diagnostics write.
const (
	// maxCapturedSchemaBytes clips one tool's parameter schema. Tool schemas are token-dense JSON,
	// and a single oversized one is exactly the hypothesis this capture exists to test, so the clip
	// has to be generous enough to show the shape that made it large.
	maxCapturedSchemaBytes = 4 * 1024
	// maxCapturedSchemasBytes caps the whole-turn schema capture.
	maxCapturedSchemasBytes = 32 * 1024
)

// capturedToolSchema is one bounded tool definition as it was actually offered to the model.
type capturedToolSchema struct {
	Name string `json:"name"`
	// ParametersJSON is the schema as serialized for the provider. The BYTES are the point: the
	// standing hypothesis for the unexplained context overflow is that EstimateTokens (chars/4)
	// under-counts token-dense JSON, and only the real payload can confirm or refute that.
	ParametersJSON string `json:"parameters_json"`
	Truncated      bool   `json:"truncated,omitempty"`
	TotalBytes     int    `json:"total_bytes"`
}

// capturedToolSchemas is the bounded capture of the tool preamble for a turn.
type capturedToolSchemas struct {
	Tools      []capturedToolSchema `json:"tools"`
	TotalTools int                  `json:"total_tools"`
	// TotalSchemaBytes is the summed UNCLIPPED size of every schema offered, so the reader can
	// compare real bytes against the estimator's token figure even when the capture was clipped.
	TotalSchemaBytes int  `json:"total_schema_bytes"`
	Clipped          bool `json:"clipped,omitempty"`
}

// captureToolSchemas produces a bounded JSON capture of the tool definitions actually sent.
//
// THE GAP THIS CLOSES: the turn that overflowed a 16384-token window on a daemon started AFTER the
// tool-schema budget reserve landed was left undiagnosed, and the release recorded that its capture
// gap was "now closed, so the next occurrence records the prompt it died on". Half true: the assembled
// MESSAGES were captured, but the tool schemas -- the thing the leading hypothesis actually blames --
// were recorded only as a scalar token estimate. A scalar cannot refute a claim about the estimator
// that produced it. With the payload recorded, the next occurrence is falsifiable: compare
// request_tool_schema_tokens against the real byte count in this capture.
func captureToolSchemas(defs []llm.ToolDef) string {
	out := capturedToolSchemas{TotalTools: len(defs)}
	budget := maxCapturedSchemasBytes
	for _, def := range defs {
		// Parameters is already json.RawMessage: the bytes the provider receives, not a re-encoding.
		// Using them directly keeps the capture faithful to what was actually sent.
		raw := def.Function.Parameters
		out.TotalSchemaBytes += len(raw)
		if budget <= 0 {
			out.Clipped = true
			continue // keep counting TotalSchemaBytes; that total is the load-bearing number
		}
		schema := string(raw)
		limit := maxCapturedSchemaBytes
		if limit > budget {
			limit = budget
		}
		truncated := false
		if len(schema) > limit {
			schema = schema[:limit]
			truncated = true
			// The top-level flag must mean "this capture is lossy", not merely "we stopped adding
			// tools". Otherwise a reader who checks only the summary treats a clipped payload as the
			// whole one, which is the same absence-reads-as-benign failure this capture exists to end.
			out.Clipped = true
		}
		budget -= len(schema)
		out.Tools = append(out.Tools, capturedToolSchema{
			Name:           def.Function.Name,
			ParametersJSON: schema,
			Truncated:      truncated,
			TotalBytes:     len(raw),
		})
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return ""
	}
	return string(encoded)
}
