// Code organization: part of package core, split from config_validation.go by responsibility to
// honor the ~500-line cap.
package core

import (
	"fmt"
	"regexp"
	"strings"
)

// ApprovalRuleActions are the actions an [[approvals.rules]] entry may take.
const (
	ApprovalActionAsk   = "ask"
	ApprovalActionAllow = "allow"
	ApprovalActionDeny  = "deny"
)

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
