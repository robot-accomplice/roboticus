// Code organization: part of package agent, split from loop_dispatch.go (~500-line cap).
// The in-turn ReAct trace: what each tool call did, for error dedup and diagnostics.
package agent

func (l *Loop) recordFailedToolTrace(callKey, execToolName string, toolDuration int64, err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.failedCalls[callKey]++
	l.traceEntries = append(l.traceEntries, ReactTraceEntry{
		ToolName:      execToolName,
		DurationMs:    toolDuration,
		Success:       false,
		ResultSummary: truncate(err.Error(), 120),
		Source:        "builtin",
	})
}

func (l *Loop) recordSuccessfulToolTrace(execToolName string, toolDuration int64, result *ToolResult) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.traceEntries = append(l.traceEntries, ReactTraceEntry{
		ToolName:      execToolName,
		DurationMs:    toolDuration,
		Success:       true,
		ResultSummary: truncate(result.Output, 120),
		Source:        result.Source,
	})
}
