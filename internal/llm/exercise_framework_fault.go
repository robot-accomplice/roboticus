// Code organization: part of package llm, split from exercise_models_run.go (~500-line cap).
// Attributing a benchmark row to the FRAMEWORK rather than to the model.
package llm

import (
	"fmt"
	"roboticus/internal/ledgervocab"
	"sort"
	"strings"
)

// FrameworkFaultReason names the framework's own refusals among a row's tool faults, or "" when
// none of them were the framework's doing.
//
// The question it answers is the one a benchmark cannot avoid: this row's tool calls did not all
// succeed, so is the resulting score a measurement of the MODEL, or of the system around it? A
// sandbox refusing a path and a policy engine denying a tool are the framework deciding; a model
// passing arguments the tool rejects, or naming a tool that does not exist, is the model's own
// doing and is exactly the quality signal the benchmark exists to capture. Excusing the second
// would stop it measuring anything.
//
// It reads the recorded status and nothing else. The predicate lives in the leaf package
// internal/ledgervocab, so writers and readers of the ledger share one vocabulary; recovering this distinction
// by matching words in the tool's output is the anti-pattern that produced the miscount it
// replaces.
//
// This is not hypothetical. A Qwen2.5-Coder-7B CODING baseline fell from 0.76 to 0.21 on
// 2026-08-04 because a write_file the sandbox refused looked exactly like a model that wrote
// nothing, and the collapsed figure then replaced the last good baseline.
func FrameworkFaultReason(faults []ToolFault) string {
	seen := map[string][]string{}
	for _, f := range faults {
		if !ledgervocab.ToolCallStatusIsFrameworkFault(f.Status) {
			continue
		}
		status := strings.ToLower(strings.TrimSpace(f.Status))
		tool := strings.TrimSpace(f.ToolName)
		if tool == "" {
			tool = "unnamed tool"
		}
		seen[status] = append(seen[status], tool)
	}
	if len(seen) == 0 {
		return ""
	}
	// Sorted so the same row always reads the same way; a rationale that reorders between runs
	// looks like a change in what happened.
	statuses := make([]string, 0, len(seen))
	for status := range seen {
		statuses = append(statuses, status)
	}
	sort.Strings(statuses)

	parts := make([]string, 0, len(statuses))
	for _, status := range statuses {
		tools := seen[status]
		sort.Strings(tools)
		parts = append(parts, fmt.Sprintf("%s (%s)", status, strings.Join(dedupeStrings(tools), ", ")))
	}
	return "framework refused this row's tool call(s): " + strings.Join(parts, "; ") +
		" -- the score may not measure the model"
}

func dedupeStrings(in []string) []string {
	out := in[:0:0]
	var last string
	for i, s := range in {
		if i > 0 && s == last {
			continue
		}
		out = append(out, s)
		last = s
	}
	return out
}
