// Code organization: part of package policy, split from engine.go (~500-line cap).
package policy

import (
	"fmt"
	"strings"

	"roboticus/internal/agent/tools"
	"roboticus/internal/security"
)

// --- Rule: Financial Drain Detection ---

// drainPatterns are tool-call argument patterns that indicate an attempt to
// drain a wallet or transfer all funds.
var drainPatterns = []string{
	"drain", "withdraw_all", "sweep", "transfer_all",
	"empty_wallet", "max_amount", "send_all",
}

type financialDrainRule struct{}

func (r *financialDrainRule) Name() string  { return "financial_drain" }
func (r *financialDrainRule) Priority() int { return 3 } // same tier as financial rule

// CheckFinancialDrain scans a tool call request for drain/withdraw-all patterns
// in both the tool name and its arguments. Returns a denial if detected.
func CheckFinancialDrain(req *ToolCallRequest) DecisionResult {
	r := &financialDrainRule{}
	return r.Evaluate(req, nil)
}

func (r *financialDrainRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	// Check tool name.
	lowerTool := strings.ToLower(req.ToolName)
	for _, pattern := range drainPatterns {
		if strings.Contains(lowerTool, pattern) {
			return Deny("financial_drain",
				fmt.Sprintf("tool name %q matches drain pattern %q", req.ToolName, pattern))
		}
	}

	// Check arguments (raw JSON string scan).
	lowerArgs := strings.ToLower(req.Arguments)
	for _, pattern := range drainPatterns {
		if strings.Contains(lowerArgs, pattern) {
			return Deny("financial_drain",
				fmt.Sprintf("arguments contain drain pattern %q", pattern))
		}
	}

	// Check for percentage-based drains (100% or "all").
	if strings.Contains(lowerArgs, `"percentage":100`) ||
		strings.Contains(lowerArgs, `"percentage": 100`) ||
		strings.Contains(lowerArgs, `"amount":"all"`) ||
		strings.Contains(lowerArgs, `"amount": "all"`) {
		return Deny("financial_drain", "arguments indicate full-balance drain")
	}

	return Allow()
}

// --- Rule: Config Protection ---

// configProtectionRule prevents write tools from modifying protected config
// files that contain sensitive fields (API keys, tokens, secrets, etc.).
type configProtectionRule struct{}

func (r *configProtectionRule) Name() string  { return "config_protection" }
func (r *configProtectionRule) Priority() int { return 7 }

// configWriteTools are tools that can modify files.
var configWriteTools = map[string]bool{
	"write_file": true,
	"bash":       true,
	"run_script": true,
}

func (r *configProtectionRule) Evaluate(req *ToolCallRequest, _ *tools.Registry) DecisionResult {
	if !configWriteTools[req.ToolName] {
		return Allow()
	}

	lowerArgs := strings.ToLower(req.Arguments)

	// Check if arguments reference a config file.
	if !security.ReferencesProtectedConfigFile(lowerArgs) {
		return Allow()
	}

	if pattern, matched := security.MatchProtectedConfigPattern(lowerArgs); matched {
		return Deny("config_protection",
			fmt.Sprintf("write to config file references protected field %q", pattern))
	}

	return Allow()
}
