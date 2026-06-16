package pipeline

import (
	"math"
	"strconv"
	"strings"
)

// ActionVerificationGuard cross-references financial action claims against
// actual tool execution in the guard context (Wave 8, #76). Unlike
// FinancialActionTruthGuard which checks for fabricated claims, this guard
// verifies that claimed amounts and recipients match tool output.
type ActionVerificationGuard struct{}

func (g *ActionVerificationGuard) Name() string { return "action_verification" }

func (g *ActionVerificationGuard) Check(content string) GuardResult {
	return GuardResult{Passed: true}
}

func (g *ActionVerificationGuard) CheckWithContext(content string, ctx *GuardContext) GuardResult {
	if ctx == nil {
		return GuardResult{Passed: true}
	}

	// Only trigger when financial tools were actually called.
	var financialResults []ToolResultEntry
	for _, tr := range ctx.ToolResults {
		lower := strings.ToLower(tr.ToolName)
		for _, prefix := range financialToolPrefixes {
			if strings.Contains(lower, prefix) {
				financialResults = append(financialResults, tr)
				break
			}
		}
	}
	if len(financialResults) == 0 {
		return GuardResult{Passed: true}
	}

	lower := strings.ToLower(content)

	// Check for success claims when tool output indicates failure.
	for _, tr := range financialResults {
		if toolResultSignalsFailure(tr) {
			// Verify the response doesn't claim success.
			successClaims := []string{
				"successfully transferred", "payment completed",
				"transfer complete", "transaction successful",
				"funds sent", "payment processed",
			}
			for _, claim := range successClaims {
				if strings.Contains(lower, claim) {
					return GuardResult{
						Passed:  false,
						Retry:   true,
						Reason:  "claimed financial success but tool reported failure",
						Verdict: GuardRetryRequested,
					}
				}
			}
		}
	}

	// Check for amount mismatches: a dollar amount claimed in the response must
	// appear in the tool output. Compare canonical (cents) VALUES, not substrings:
	// a substring check made "$100" match "$1000", so a fabricated smaller amount
	// passed verification against a larger real one (false negative).
	responseAmounts := extractDollarAmounts(lower)
	if len(responseAmounts) > 0 {
		outputAmounts := map[string]bool{}
		for _, tr := range financialResults {
			for _, a := range extractDollarAmounts(strings.ToLower(tr.Output)) {
				if norm, ok := normalizeAmount(a); ok {
					outputAmounts[norm] = true
				}
			}
		}
		for _, amt := range responseAmounts {
			norm, ok := normalizeAmount(amt)
			if !ok {
				// Unparseable claimed amount — can't verify it, so don't invent a
				// verdict either way.
				continue
			}
			if !outputAmounts[norm] {
				return GuardResult{
					Passed:  false,
					Retry:   true,
					Reason:  "response contains dollar amount not found in tool output: " + amt,
					Verdict: GuardRetryRequested,
				}
			}
		}
	}

	return GuardResult{Passed: true}
}

// extractDollarAmounts finds $X.XX patterns in text.
func extractDollarAmounts(text string) []string {
	var amounts []string
	for i := 0; i < len(text)-1; i++ {
		if text[i] == '$' {
			j := i + 1
			for j < len(text) && (text[j] >= '0' && text[j] <= '9' || text[j] == '.' || text[j] == ',') {
				j++
			}
			if j > i+1 {
				amounts = append(amounts, text[i:j])
			}
		}
	}
	return amounts
}

// normalizeAmount canonicalizes a "$X[.YY]" token to an integer-cents string so
// amounts compare by VALUE, not text: "$100", "$100.00" and "$100" all map to
// "10000", while "$1000" maps to "100000" and so cannot match "$100". Returns
// false for tokens that don't parse as a number.
func normalizeAmount(raw string) (string, bool) {
	s := strings.ReplaceAll(strings.TrimPrefix(strings.TrimSpace(raw), "$"), ",", "")
	if s == "" {
		return "", false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return "", false
	}
	return strconv.FormatInt(int64(math.Round(f*100)), 10), true
}
