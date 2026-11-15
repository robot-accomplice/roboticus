// Code organization: part of package policy, split from approvals.go by responsibility to honor
// the ~500-line cap.
package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// ApprovalRule is one argument-aware approval decision. It mirrors core.ApprovalRule; policy does
// not import core, so the daemon maps one onto the other at build time.
type ApprovalRule struct {
	Name    string `toml:"name"`
	Tool    string `toml:"tool"`
	Field   string `toml:"field"`
	Pattern string `toml:"pattern"`
	Action  string `toml:"action"`
}

// The actions an approval rule may take. They mirror core.ApprovalAction*.
const (
	ApprovalActionAsk   = "ask"
	ApprovalActionAllow = "allow"
	ApprovalActionDeny  = "deny"
)

// compiledApprovalRule is a rule with its pattern compiled once at manager build.
type compiledApprovalRule struct {
	name   string
	tool   string
	field  string
	re     *regexp.Regexp
	action string
}

// compileApprovalRules compiles every rule's pattern once.
//
// A pattern that does not compile FAILS CLOSED: the rule keeps its tool and becomes an
// unconditional "ask" for it, whatever action it declared. Dropping it instead would turn an
// operator's "deny" into silent execution. core.validateApprovalRules refuses the same config at
// startup, so this path is only reached by a manager built outside config loading (a test, or an
// embedder). The rule's name carries the reason so the approval row says why it asked.
func compileApprovalRules(rules []ApprovalRule) []compiledApprovalRule {
	compiled := make([]compiledApprovalRule, 0, len(rules))
	for i, rule := range rules {
		name := rule.Name
		if name == "" {
			name = fmt.Sprintf("rules[%d]", i)
		}
		re, err := regexp.Compile(rule.Pattern)
		if err != nil {
			compiled = append(compiled, compiledApprovalRule{
				name:   name + " (invalid pattern, gating)",
				tool:   rule.Tool,
				field:  "",
				re:     nil,
				action: ApprovalActionAsk,
			})
			continue
		}
		compiled = append(compiled, compiledApprovalRule{
			name: name, tool: rule.Tool, field: rule.Field, re: re, action: rule.Action,
		})
	}
	return compiled
}

// matches reports whether this rule applies to a call's arguments. A rule with no compiled
// pattern (an invalid one) matches every call to its tool, which is how it fails closed.
func (r compiledApprovalRule) matches(toolName string, args map[string]json.RawMessage) bool {
	if r.tool != toolName {
		return false
	}
	if r.re == nil {
		return true
	}
	raw, ok := args[r.field]
	if !ok {
		return false
	}
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return r.re.MatchString(one)
	}
	// A recipient field is usually a list. Any element that matches makes the rule apply: a
	// message to one outside address is an outside message, whoever else is on it.
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		for _, v := range many {
			if r.re.MatchString(v) {
				return true
			}
		}
	}
	return false
}

// matchApprovalRule returns the rule that decides this call, or nil when none applies.
//
// Precedence between matching rules is deny > ask > allow, by STRENGTH and not by file order.
// Order would make the safe configuration depend on where the operator happened to write the line.
//
// The consequence is deliberate and worth stating: a narrow "allow" does NOT carve an exception
// out of a broad "ask". When both match the same call, the call is gated. An operator who wants
// one address to pass must write the ask so that it does not match that address, because the
// framework cannot tell a considered exception from a mistake, and gating the call is the
// recoverable error.
//
// Go regular expressions are RE2 and have no negative lookahead, so a rule cannot say "anything
// except the internal domain" directly. An operator names the addresses or domains the rule is
// about. A tool whose risky arguments cannot be described this way belongs in gated_tools.
func (m *ApprovalManager) matchApprovalRule(toolName, toolInput string) *compiledApprovalRule {
	if len(m.rules) == 0 {
		return nil
	}
	var args map[string]json.RawMessage
	// Unparseable arguments are not a reason to skip the rules: an invalid-pattern rule still
	// gates its tool. A nil map simply has no fields, so field rules do not match.
	_ = json.Unmarshal([]byte(toolInput), &args)

	var best *compiledApprovalRule
	for i := range m.rules {
		rule := &m.rules[i]
		if !rule.matches(toolName, args) {
			continue
		}
		if best == nil || approvalActionRank(rule.action) > approvalActionRank(best.action) {
			best = rule
		}
	}
	return best
}

// approvalActionRank orders the actions by strength. An unknown action ranks with deny so a
// typo gates rather than runs.
func approvalActionRank(action string) int {
	switch action {
	case ApprovalActionAllow:
		return 1
	case ApprovalActionAsk:
		return 2
	default:
		return 3
	}
}

// ClassifyCall returns how ONE CALL should be handled, and the name of the rule that decided it.
//
// It is ClassifyTool plus the operator's [[approvals.rules]]. blocked_tools still wins: an "allow"
// rule can lift a tool out of gated_tools, never out of blocked_tools, so the name list stays the
// hard control it is documented to be. With no matching rule the answer is ClassifyTool's, and the
// returned rule name is empty.
func (m *ApprovalManager) ClassifyCall(toolName, toolInput string) (ToolClassification, string) {
	if m.blocked[toolName] {
		return ToolBlocked, ""
	}
	rule := m.matchApprovalRule(toolName, toolInput)
	if rule == nil {
		return m.ClassifyTool(toolName), ""
	}
	switch rule.action {
	case ApprovalActionDeny:
		return ToolBlocked, rule.name
	case ApprovalActionAllow:
		return ToolSafe, rule.name
	default:
		return ToolGated, rule.name
	}
}
