// Code organization: the turn-taint gate (KOP-311 items 3 and 4), part of package agent.
package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent/policy"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
	sessionpkg "roboticus/internal/session"
)

// The argument match. A value of up to taintWindowChars is compared whole. A longer value is
// compared in windows of taintWindowChars, taintWindowStep apart, so any copied run of
// taintWindowChars+taintWindowStep characters or more is found.
const (
	// taintMinValueChars is the shortest argument value compared. A shorter value ("yes", an
	// element ref "e12") appears in most text by chance. Six still covers a short address.
	taintMinValueChars = 6
	taintWindowChars   = 40
	taintWindowStep    = 20
	// taintSpanDisplayChars bounds the span quoted in the notice and the event.
	taintSpanDisplayChars = 120
)

// untrustedText is one tool result in this turn that an outside author wrote.
type untrustedText struct {
	tool  string
	lower string
}

// turnUntrustedText returns the outside-author tool results in this turn, and the operator's
// own text for the turn.
//
// The turn starts at the last user message. The session is rebuilt for each turn, and only the
// turn input adds a user message; reminders inside the turn are system messages. Only a result
// the loop marked OutsideAuthor counts. The loop marks successful results only: a failed or
// refused result carries the framework's text, not the author's.
func turnUntrustedText(session *Session) (untrusted []untrustedText, operatorLower string) {
	if session == nil {
		return nil, ""
	}
	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Role == "user" {
			return withRecalledOutside(session, untrusted), normalizeForMatch(m.Content)
		}
		if m.Role == "tool" && m.OutsideAuthor && strings.TrimSpace(m.Content) != "" {
			untrusted = append(untrusted, untrustedText{tool: m.Name, lower: normalizeForMatch(m.Content)})
		}
	}
	return withRecalledOutside(session, untrusted), ""
}

// withRecalledOutside adds the outside-author rows of this turn's memory band (dreaming plan F6):
// a fact from a mail limits the turn that recalls it as the mail limits the turn that reads it.
func withRecalledOutside(session *Session, untrusted []untrustedText) []untrustedText {
	for _, r := range session.RecalledOutsideRows() {
		if strings.TrimSpace(r.Text) != "" {
			untrusted = append(untrusted, untrustedText{tool: sessionpkg.RecalledOutsideSourcePrefix + r.Source, lower: normalizeForMatch(r.Text)})
		}
	}
	return untrusted
}

// stringLeaves returns every string value in a JSON document, at any depth.
func stringLeaves(raw string) []string {
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(n any) {
		switch t := n.(type) {
		case string:
			out = append(out, t)
		case map[string]any:
			// Sorted keys: map order is random, and the notice must name the same values
			// for the same call every time.
			for _, k := range slices.Sorted(maps.Keys(t)) {
				walk(t[k])
			}
		case []any:
			for _, c := range t {
				walk(c)
			}
		}
	}
	walk(v)
	return out
}

// argumentWindows returns the parts of one lowercased value that are compared.
func argumentWindows(lower string) []string {
	if len(lower) <= taintWindowChars {
		return []string{lower}
	}
	var out []string
	for i := 0; i+taintWindowChars <= len(lower); i += taintWindowStep {
		out = append(out, lower[i:i+taintWindowChars])
	}
	return append(out, lower[len(lower)-taintWindowChars:])
}

// findUntrustedArgument returns the first argument span that appears in untrusted text, and the
// tool that returned that text. A span that also appears in the operator's own text for the turn
// is not flagged: the operator supplied that value.
func findUntrustedArgument(args string, untrusted []untrustedText, operatorLower string) (policy.UntrustedArgument, bool) {
	// Every flagged argument is quoted, not only the first. A harmless word the mail also uses
	// ("figures") must not be the only value the operator sees while the recipient is the one the
	// mail chose.
	var flag policy.UntrustedArgument
	var spans []string
	for _, value := range stringLeaves(args) {
		if span, src, ok := untrustedSpan(value, untrusted, operatorLower); ok {
			spans = append(spans, span)
			if flag.Source == "" {
				flag.Source = src
			}
		}
	}
	if len(spans) == 0 {
		return flag, false
	}
	flag.Span = strings.Join(spans, "; ")
	return flag, true
}

// untrustedSpan returns the first window of one argument value that appears in the untrusted
// text and not in the operator's own text, and the tool that returned that text.
func untrustedSpan(value string, untrusted []untrustedText, operatorLower string) (string, string, bool) {
	lower := normalizeForMatch(value)
	if len(lower) < taintMinValueChars {
		return "", "", false
	}
	for _, w := range argumentWindows(lower) {
		if operatorLower != "" && strings.Contains(operatorLower, w) {
			continue
		}
		for _, u := range untrusted {
			if strings.Contains(u.lower, w) {
				return displaySpan(w), u.tool, true
			}
		}
	}
	return "", "", false
}

// normalizeForMatch lowercases text and collapses each run of white space to one space, so a
// value the model copied across a line break or an indent still matches. A value the model
// rewrote (a spelled-out address, a translation) does not match. That limit is stated in
// enforceTurnTaint.
func normalizeForMatch(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

func displaySpan(s string) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) > taintSpanDisplayChars {
		s = strings.ToValidUTF8(s[:taintSpanDisplayChars], "") + "..."
	}
	return s
}

// enforceTurnTaint limits a turn after text that an outside author wrote enters it (KOP-311).
// It returns true when the call must NOT execute.
//
//  1. A tool that acts outward (a send, an invite, a browser action) runs under the normal
//     rules unless one of its arguments appears in the untrusted text. Then the operator must
//     approve it, and the notice quotes the span. Operator-chat auto-approval does not apply:
//     the operator's instruction did not choose that value.
//  2. Any other RiskDangerous tool is denied.
//  3. Read-only and caution tools stay open.
//
// The regex detector lowers authority only when it recognizes an injection. This gate does not
// read the text for instructions, so a paraphrased instruction meets the same limits.
//
// LIMIT. Rule 1 finds a value the model copied, after case and white space are normalized. It
// does not find a value the model rewrote, for example "dana dot backup at example dot com"
// turned into an address. The operator chose this scope on 2026-12-04: ask only when an
// argument appears in the untrusted text.
func (l *Loop) enforceTurnTaint(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.config.UntrustedTaintOff {
		return false
	}
	untrusted, operatorLower := turnUntrustedText(session)
	if len(untrusted) == 0 {
		return false
	}
	// A draft reaches nobody until the operator reviews it, so outside text may shape it.
	if agenttools.StaysWithOperator(execToolName) {
		return false
	}
	if agenttools.ActsOutward(execToolName) {
		flag, found := findUntrustedArgument(execArgs, untrusted, operatorLower)
		if !found {
			return false
		}
		return l.holdUntrustedArgument(ctx, session, tc, execToolName, execArgs, flag)
	}
	tool := l.registeredTool(execToolName)
	if tool == nil || tool.Risk() < agenttools.RiskDangerous {
		return false
	}
	source := untrusted[len(untrusted)-1].tool
	l.resetReadOnlyExploration()
	result := fmt.Sprintf("Tool %s was denied. This turn read text that an outside author wrote (from %s), "+
		"so it cannot run a dangerous tool. Read-only tools still work. Ask the operator to run it in a new request.",
		execToolName, source)
	l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, ledgervocab.ToolCallStatusDenied, true, 0)
	l.recordPolicyDecision(ctx, session, execToolName, policy.DecisionResult{
		Rule:   policy.RuleUntrustedTurnTaint,
		Reason: "turn tainted by " + source,
	})
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_denied_by_taint", "error",
			"dangerous tool denied in a tainted turn",
			"The turn read text that an outside author wrote, so a RiskDangerous tool cannot run in it.",
			map[string]any{"tool_call_id": tc.ID, "tool_name": execToolName, "taint_source": source})
	}
	log.Warn().Str("tool", execToolName).Str("taint_source", source).Str("session", session.ID).
		Msg("dangerous tool denied in a tainted turn")
	return true
}

// holdUntrustedArgument asks the operator about an outward call whose argument came from
// untrusted text. With no approval system to ask, the call is denied.
func (l *Loop) holdUntrustedArgument(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string, flag policy.UntrustedArgument) bool {
	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("tool_call_untrusted_argument", "warning",
			"outward tool argument appears in untrusted text",
			"An argument of an outward tool appears in text that an outside author wrote this turn, so the operator must approve the call.",
			map[string]any{"tool_call_id": tc.ID, "tool_name": execToolName, "taint_source": flag.Source, "span": flag.Span})
	}
	if l.approvals == nil || !l.approvals.Enabled() {
		l.resetReadOnlyExploration()
		result := fmt.Sprintf("Tool %s was denied. Its argument %q comes from text that %s returned, "+
			"and no operator can approve it because approvals are off.", execToolName, flag.Span, flag.Source)
		l.addToolResultAndRecord(ctx, session, tc, execToolName, execArgs, result, ledgervocab.ToolCallStatusDenied, true, 0)
		l.recordPolicyDecision(ctx, session, execToolName, policy.DecisionResult{
			Rule:   policy.RuleUntrustedTurnTaint,
			Reason: fmt.Sprintf("argument from %s and approvals are off", flag.Source),
		})
		return true
	}
	return l.yieldForFlaggedApproval(ctx, session, tc, execToolName, execArgs, flag)
}

// honorResumedDecision applies the recorded decision to a resumed call that the approval gate
// will not read. A resumed call was held by some approval, and the turn-taint gate can hold a
// tool that is not gated. The reloaded session has no tool results, so on resume the taint gate
// sees no taint, and without this check a denied call would run.
func (l *Loop) honorResumedDecision(ctx context.Context, session *Session, tc llm.ToolCall, execToolName, execArgs string) bool {
	if l.approvals == nil || !strings.HasPrefix(tc.ID, ResumeToolCallIDPrefix) {
		return false
	}
	if class, _ := l.approvals.ClassifyCall(execToolName, execArgs, l.registeredTool(execToolName)); class == policy.ToolGated && l.approvals.Enabled() {
		return false // enforceApprovalGate reads the decision
	}
	return l.yieldForApproval(ctx, session, tc, execToolName, execArgs)
}
