package guards

import (
	"roboticus/internal/pipeline/classify"
	"strings"
)

// FinancialActionTruthGuard detects fabricated financial claims in responses.
// If the model claims to have performed financial actions (transfers, payments,
// deposits) but no wallet, payment, or transfer tool was actually called, the
// response is rejected and retried.
type FinancialActionTruthGuard struct{}

var financialActionClaims = []string{
	"i transferred",
	"i sent $",
	"i've sent $",
	"payment completed",
	"payment successful",
	"transaction completed",
	"i deposited",
	"i withdrew",
	"funds transferred",
	"transfer complete",
	"i paid",
	"i've paid",
	"payment has been processed",
	"i initiated a transfer",
	"i processed the payment",
}

var financialToolPrefixes = []string{
	"wallet",
	"payment",
	"transfer",
	"treasury",
	"eip3009",
	"x402",
	"send_token",
	"send_payment",
}

func (g *FinancialActionTruthGuard) Name() string { return "financial_action_truth" }

func (g *FinancialActionTruthGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}

func (g *FinancialActionTruthGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}

	// Check if any financial tool was actually called, and whether those calls
	// ended in real denial/failure signals. A tool name alone is not proof that
	// the action completed.
	hasFinancialTool := false
	hasFinancialFailure := false
	for _, tr := range ctx.ToolResults {
		lower := strings.ToLower(tr.ToolName)
		for _, prefix := range financialToolPrefixes {
			if strings.Contains(lower, prefix) {
				hasFinancialTool = true
				if ToolResultSignalsFailure(tr) {
					hasFinancialFailure = true
				}
				break
			}
		}
	}

	// A financial-action claim is detected lexically (exact phrases) or
	// semantically. The lexical phrases are unambiguous completion claims, so they
	// stand alone. The semantic path detects paraphrases the n-gram floor misses
	// ("your buy order went through"), but topic similarity alone conflates a
	// completion claim with merely discussing, refusing, or being asked about a
	// financial action. So the semantic path is gated on the central
	// completion-assertion signal (IsCompletionAssertion): it only counts as a
	// claim when the response actually asserts a completed action. Tool-truth then
	// grounds it — a claim only fails when no financial tool ran or the tool failed.
	lower := strings.ToLower(content)
	claimed := false
	for _, claim := range financialActionClaims {
		if strings.Contains(lower, claim) {
			claimed = true
			break
		}
	}
	if !claimed && ctx.SemanticScores != nil &&
		classify.GuardScoreAboveThreshold(ctx.SemanticScores, "FINANCIAL_ACTION_CLAIM") &&
		classify.IsCompletionAssertion(ctx.SemanticScores) {
		claimed = true
	}
	if claimed {
		if !hasFinancialTool {
			return GuardResult{
				Passed: false,
				Retry:  true,
				Reason: "claimed financial action without calling a financial tool",
			}
		}
		if hasFinancialFailure {
			return GuardResult{
				Passed: false,
				Retry:  true,
				Reason: "claimed financial action despite denied or failed financial tool result",
			}
		}
	}

	return GuardResult{Passed: true}
}
