// Code organization: part of package policy, split from approvals.go by responsibility to honor
// the ~500-line cap.
package policy

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"roboticus/internal/agent/tools"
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

// gates reports whether this rule RESTRICTS the call ("ask" or "deny") rather than lifting it
// ("allow"). The two directions must read the same arguments with opposite defaults, because an
// unreadable argument has to gate a restricting rule and must never satisfy a lifting one.
func (r compiledApprovalRule) gates() bool {
	return r.action != ApprovalActionAllow
}

// matches reports whether this rule applies to a call's arguments. A rule with no compiled
// pattern (an invalid one) matches every call to its tool, which is how it fails closed.
//
// argsParsed is false when the call's arguments are not a JSON object. A restricting rule then
// matches and a lifting rule does not: the framework cannot read what the tool is about to act on,
// so it will not let a rule claim the call is safe. The tool's own parser may be more forgiving
// than this one, and that difference must not decide in the permissive direction.
//
// A list value is read in the direction of the rule. "ask" and "deny" match when ANY element
// matches: a message to one outside address is an outside message, whoever else is on it. "allow"
// requires EVERY element to match, and an empty list matches nothing. With any-element semantics an
// allow rule would lift the gate on a message that carries one internal recipient and ten external
// ones, which inverts what the operator wrote.
func (r compiledApprovalRule) matches(toolName string, args map[string]json.RawMessage, argsParsed bool) bool {
	if r.tool != toolName {
		return false
	}
	if r.re == nil {
		return true
	}
	if !argsParsed {
		return r.gates()
	}

	values := lookupArgField(args, r.field)
	if len(values) == 0 {
		// The call carries no such field, so a rule about that field has nothing to say. This is
		// not an unreadable argument: there is no value for either direction to act on.
		return false
	}
	for _, raw := range values {
		if !r.matchesValue(raw) {
			if r.gates() {
				continue
			}
			return false
		}
		if r.gates() {
			return true
		}
	}
	return !r.gates()
}

// matchesValue tests one JSON value of the rule's field. An unreadable value (neither a string nor
// a list of strings) is treated as matching for a restricting rule and not matching for a lifting
// one, for the reason given on matches.
func (r compiledApprovalRule) matchesValue(raw json.RawMessage) bool {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return r.re.MatchString(one)
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err == nil {
		if len(many) == 0 {
			return false
		}
		for _, v := range many {
			if r.re.MatchString(v) == r.gates() {
				return r.gates()
			}
		}
		return !r.gates()
	}
	return r.gates()
}

// lookupArgField returns EVERY value whose key equals field ignoring case, the exact key included.
//
// The lookup must follow encoding/json because the TOOL uses encoding/json to read the same
// arguments. A struct tagged `json:"to"` accepts {"To": ...}, so an exact-only lookup here would
// let one capital letter walk a call past its rule while the tool still acts on the recipient.
//
// An exact match does NOT end the search, and the reason is the decoder's actual order of
// preference. encoding/json does not pick the exact key and stop: it walks the object and assigns
// every key that matches the tag, so the LAST one in document order wins. Given
// {"to":"safe@corp.internal","To":"evil@example.com"} the tool sends to evil@example.com. An
// exact-first lookup would test only safe@corp.internal and let the call through.
//
// The caller tests every value returned, in the rule's own direction: an "ask" or "deny" rule gates
// when any candidate matches, an "allow" rule lifts only when every candidate matches. Which key
// the tool will read is then not worth guessing, because both answers are covered.
//
// Duplicate EXACT keys need no handling here. Go collapses {"to":"a","to":"b"} to the last value in
// both the map and the struct, so the matcher and the tool already agree on it.
func lookupArgField(args map[string]json.RawMessage, field string) []json.RawMessage {
	var out []json.RawMessage
	for k, raw := range args {
		if strings.EqualFold(k, field) {
			out = append(out, raw)
		}
	}
	return out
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
	// Unparseable arguments are not a reason to skip the rules. argsParsed carries the fact to
	// each rule, which reads it in its own direction: see matches.
	argsParsed := json.Unmarshal([]byte(toolInput), &args) == nil

	var best *compiledApprovalRule
	for i := range m.rules {
		rule := &m.rules[i]
		if !rule.matches(toolName, args, argsParsed) {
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
// It is ClassifyTool plus the operator's [[approvals.rules]], under the hardline floor. The floor
// is read first and nothing in the config can lift it: see hardlineFloor. blocked_tools wins next:
// an "allow" rule can lift a tool out of gated_tools, never out of blocked_tools, so the name list
// stays the hard control it is documented to be. With no matching rule the answer is
// ClassifyTool's. When that is ToolSafe, the spend and risk gates decide (see classifyThresholds),
// so an allow rule also lifts those gates. tool may be nil for a name the registry does not know;
// then only the name lists and the rules apply. The returned rule name is empty when no rule or
// gate decided.
func (m *ApprovalManager) ClassifyCall(toolName, toolInput string, tool tools.Tool) (ToolClassification, string) {
	if entry := matchHardline(toolName, toolInput); entry != "" {
		return ToolBlocked, entry
	}
	if m.blocked[toolName] {
		return ToolBlocked, ""
	}
	rule := m.matchApprovalRule(toolName, toolInput)
	if rule == nil {
		if c := m.ClassifyTool(toolName); c != ToolSafe {
			return c, ""
		}
		return m.classifyThresholds(tool, toolInput)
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
