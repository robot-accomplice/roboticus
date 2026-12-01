package guards

// retryWithGuardsResume runs the guard chain starting at resumeIndex,
// skipping guards that have already been checked in a prior pass.
func retryWithGuardsResume(
	chain *GuardChain,
	content string,
	ctx *GuardContext,
	resumeIndex int,
) ApplyResult {
	result := ApplyResult{Content: content}
	for i := resumeIndex; i < len(chain.guards); i++ {
		g := chain.guards[i]
		var gr GuardResult
		if cg, ok := g.(ContextualGuard); ok && ctx != nil {
			gr = cg.CheckWithContext(result.Content, ctx)
		} else {
			gr = g.Check(result.Content)
		}
		if !gr.Passed {
			result.Violations = append(result.Violations, g.Name())
			result.ContractEvents = append(result.ContractEvents, buildGuardContractEvent(g.Name(), gr))
			if gr.Blocked || gr.Verdict == GuardBlocked {
				result.Blocked = true
				result.BlockReason = gr.Reason
				result.Content = ""
				return result
			}
			if gr.Retry {
				result.RetryRequested = true
				result.RetryReason = gr.Reason
				return result
			}
			if gr.Content != "" {
				result.Content = gr.Content
			}
		}
	}
	return result
}
