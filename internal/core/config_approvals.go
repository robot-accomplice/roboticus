// Code organization: part of package core, split from config_types.go by responsibility to honor the ~500-line cap.
package core

import (
	"fmt"
	"regexp"
	"strings"
)

// ApprovalsConfig controls human-in-the-loop tool gating.
type ApprovalsConfig struct {
	// Enabled is human-in-the-loop tool gating.
	Enabled bool `json:"enabled" toml:"enabled" mapstructure:"enabled"`
	// GatedTools is tools requiring approval. (with `enabled`)
	GatedTools []string `json:"gated_tools" toml:"gated_tools" mapstructure:"gated_tools"`
	// BlockedTools is tools always blocked.
	BlockedTools []string `json:"blocked_tools" toml:"blocked_tools" mapstructure:"blocked_tools"`
	// TimeoutSeconds is approval wait timeout. (with `enabled`)
	TimeoutSeconds int `json:"timeout_seconds" toml:"timeout_seconds" mapstructure:"timeout_seconds"`
	// Rules decide per CALL rather than per tool name. gated_tools and blocked_tools can only
	// say "always" or "never" for a whole tool, so an operator who wants approval for mail to an
	// outside address has to gate every message, including the internal ones. A rule matches one
	// field of the call's arguments against a regular expression and chooses ask, allow or deny.
	Rules []ApprovalRule `json:"rules,omitempty" toml:"rules" mapstructure:"rules"`
	// Approvers are the operator ids that may approve or deny a request. Empty (the default) lets
	// every operator decide. A decision from an operator outside the list is refused and recorded,
	// and the request stays pending.
	Approvers []string `json:"approvers,omitempty" toml:"approvers" mapstructure:"approvers"`
	// SpendThreshold is in dollars. A call to a tool that declares a spend asks for approval when
	// the spend is above it. A spend the tool cannot read also asks. 0 (the default) turns it off.
	SpendThreshold float64 `json:"spend_threshold,omitempty" toml:"spend_threshold" mapstructure:"spend_threshold"`
	// RequireConfirmation asks for approval by the tool's declared risk: "never" (the default),
	// "caution" (caution and dangerous tools), "dangerous" (dangerous tools) or "always".
	RequireConfirmation string `json:"require_confirmation,omitempty" toml:"require_confirmation" mapstructure:"require_confirmation"`
}

// ApprovalRule is one argument-aware approval decision. See ApprovalsConfig.Rules.
type ApprovalRule struct {
	// Name labels the rule in the approval row and in the diagnostics. Empty gets "rules[i]".
	Name string `json:"name,omitempty" toml:"name" mapstructure:"name"`
	// Tool is the tool name the rule applies to. Required.
	Tool string `json:"tool" toml:"tool" mapstructure:"tool"`
	// Field is a top-level key of the call's JSON arguments, matched the way encoding/json matches
	// it: exactly first, then ignoring case. A string value matches the pattern directly. For a
	// list of strings, "ask" and "deny" match when ANY element matches, and "allow" requires EVERY
	// element to match (an empty list matches nothing). Arguments the framework cannot read gate an
	// "ask" or "deny" rule and never satisfy an "allow" rule.
	Field string `json:"field" toml:"field" mapstructure:"field"`
	// Pattern is a Go regular expression tested against the field value. It is not anchored, so
	// "@example\\.com$" matches a suffix and "." matches everything.
	Pattern string `json:"pattern" toml:"pattern" mapstructure:"pattern"`
	// Action is "ask" (require approval), "allow" (run without approval even when the tool is in
	// gated_tools) or "deny" (refuse the call). Required.
	Action string `json:"action" toml:"action" mapstructure:"action"`
}

// --- Validation of the approvals rules ---
// ApprovalRuleActions are the actions an [[approvals.rules]] entry may take.
const (
	ApprovalActionAsk   = "ask"
	ApprovalActionAllow = "allow"
	ApprovalActionDeny  = "deny"
)

// The values of approvals.require_confirmation. Empty means ConfirmNever.
const (
	ConfirmNever     = "never"
	ConfirmCaution   = "caution"
	ConfirmDangerous = "dangerous"
	ConfirmAlways    = "always"
)

// ValidConfirmationLevel reports whether s is a value approvals.require_confirmation accepts.
// Empty is valid and means ConfirmNever.
func ValidConfirmationLevel(s string) bool {
	switch s {
	case "", ConfirmNever, ConfirmCaution, ConfirmDangerous, ConfirmAlways:
		return true
	}
	return false
}

// validateApprovalRules refuses a malformed approval rule at startup.
//
// The daemon fails to start rather than dropping the rule, because a dropped rule is silent and
// its direction is unknowable: an "ask" or "deny" the operator wrote and the framework ignored is
// a fail-open, and an "allow" that is ignored is a surprise gate. The manager also fails closed on
// a pattern it cannot compile (see policy.compileApprovalRules), so a config that reaches it
// through another path still gates rather than runs.
//
// It also refuses a blank approvals.approvers entry. The manager compares operator ids exactly, so a
// blank entry would admit a decision that names no operator.
func (c *Config) validateApprovalRules() error {
	if c.Approvals.SpendThreshold < 0 {
		return fmt.Errorf("%w: approvals.spend_threshold must be 0 or more, got %v", ErrConfig, c.Approvals.SpendThreshold)
	}
	if !ValidConfirmationLevel(c.Approvals.RequireConfirmation) {
		return fmt.Errorf("%w: approvals.require_confirmation must be %q, %q, %q or %q, got %q", ErrConfig,
			ConfirmNever, ConfirmCaution, ConfirmDangerous, ConfirmAlways, c.Approvals.RequireConfirmation)
	}
	for i, approver := range c.Approvals.Approvers {
		if strings.TrimSpace(approver) == "" {
			return fmt.Errorf("%w: approvals.approvers[%d] is blank", ErrConfig, i)
		}
	}
	for i, rule := range c.Approvals.Rules {
		label := rule.Name
		if label == "" {
			label = fmt.Sprintf("rules[%d]", i)
		}
		switch rule.Action {
		case ApprovalActionAsk, ApprovalActionAllow, ApprovalActionDeny:
		default:
			return fmt.Errorf("%w: approvals.%s: action must be %q, %q or %q, got %q",
				ErrConfig, label, ApprovalActionAsk, ApprovalActionAllow, ApprovalActionDeny, rule.Action)
		}
		if rule.Tool == "" {
			return fmt.Errorf("%w: approvals.%s: tool is required", ErrConfig, label)
		}
		if rule.Field == "" {
			return fmt.Errorf("%w: approvals.%s: field is required", ErrConfig, label)
		}
		if rule.Pattern == "" {
			return fmt.Errorf("%w: approvals.%s: pattern is required", ErrConfig, label)
		}
		if _, err := regexp.Compile(rule.Pattern); err != nil {
			return fmt.Errorf("%w: approvals.%s: pattern %q does not compile: %v",
				ErrConfig, label, rule.Pattern, err)
		}
	}
	return nil
}
