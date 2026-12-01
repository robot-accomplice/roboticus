package policy

import "testing"

// mailRules is the config KOP-373 exists for: ONE rule that asks for an external recipient and
// says nothing about an internal one. Before this rule an operator had only gated_tools, which
// gates send_email for every recipient including the internal ones.
//
// The pattern names the external domain rather than negating the internal one because Go regular
// expressions are RE2 and have no negative lookahead. See matchApprovalRule.
func mailRules() ApprovalsConfig {
	return ApprovalsConfig{
		Enabled: true,
		Rules: []ApprovalRule{{
			Name:    "external recipient",
			Tool:    "send_email",
			Field:   "to",
			Pattern: `@example\.com$`,
			Action:  ApprovalActionAsk,
		}},
	}
}

// TestClassifyCall_ExternalRecipientAsksInternalPasses is the acceptance test for KOP-373.
//
// It proves the thing a tool-name list cannot do: the SAME tool asks for one call and passes for
// another, decided on the call's arguments. The list form is included because a recipient field
// is usually a list, and a message to one outside address is an outside message whoever else is
// on it.
func TestClassifyCall_ExternalRecipientAsksInternalPasses(t *testing.T) {
	m := NewApprovalManager(mailRules())

	cases := []struct {
		name     string
		input    string
		want     ToolClassification
		wantRule string
	}{
		{"external recipient asks", `{"to":"zack@example.com","body":"hi"}`, ToolGated, "external recipient"},
		{"internal recipient passes", `{"to":"zack@corp.internal","body":"hi"}`, ToolSafe, ""},
		{"list with one external asks", `{"to":["a@corp.internal","b@example.com"]}`, ToolGated, "external recipient"},
		{"list of internal passes", `{"to":["a@corp.internal","b@corp.internal"]}`, ToolSafe, ""},
		{"absent field passes", `{"body":"hi"}`, ToolSafe, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, rule := m.ClassifyCall("send_email", tc.input, nil)
			if got != tc.want {
				t.Errorf("classification = %v, want %v", got, tc.want)
			}
			if rule != tc.wantRule {
				t.Errorf("matched rule = %q, want %q", rule, tc.wantRule)
			}
		})
	}
}

// TestRequestApproval_RowNamesTheMatchedRule proves the operator-facing approval row carries the
// name of the rule that caused the ask. The row IS the approval queue: with several rules in play
// an operator who cannot see which one stopped a call cannot tell a rule that works from one that
// is too wide.
func TestRequestApproval_RowNamesTheMatchedRule(t *testing.T) {
	m := NewApprovalManager(mailRules())
	fp := &fakePersister{}
	m.SetPersister(fp)

	req := m.RequestApproval("r1", "send_email", `{"to":"zack@example.com"}`, "s1", "t1", Requester{})
	if req.MatchedRule != "external recipient" {
		t.Errorf("in-memory request names rule %q, want %q", req.MatchedRule, "external recipient")
	}
	if got := fp.ruleOf("r1"); got != "external recipient" {
		t.Errorf("persisted row names rule %q, want %q", got, "external recipient")
	}

	// A tool gated by the NAME LIST has no rule to name, and the row must say so rather than
	// borrow an unrelated rule's name.
	byList := NewApprovalManager(ApprovalsConfig{Enabled: true, GatedTools: []string{"bash"}})
	fp2 := &fakePersister{}
	byList.SetPersister(fp2)
	req2 := byList.RequestApproval("r2", "bash", `{"command":"ls"}`, "s1", "t1", Requester{})
	if req2.MatchedRule != "" {
		t.Errorf("gated_tools ask names rule %q, want empty", req2.MatchedRule)
	}
	if got := fp2.ruleOf("r2"); got != "" {
		t.Errorf("gated_tools row names rule %q, want empty", got)
	}
}

// TestClassifyCall_PrecedenceIsByStrengthNotFileOrder pins the rule that makes a config safe to
// read: the strongest matching action wins whichever way round the operator wrote the lines. The
// same two rules are declared in both orders and must give the same answer.
func TestClassifyCall_PrecedenceIsByStrengthNotFileOrder(t *testing.T) {
	ask := ApprovalRule{Name: "ask ext", Tool: "send_email", Field: "to", Pattern: `@example\.com$`, Action: ApprovalActionAsk}
	allow := ApprovalRule{Name: "allow zack", Tool: "send_email", Field: "to", Pattern: `^zack@`, Action: ApprovalActionAllow}
	deny := ApprovalRule{Name: "deny press", Tool: "send_email", Field: "to", Pattern: `^press@`, Action: ApprovalActionDeny}

	input := `{"to":"zack@example.com"}`
	denied := `{"to":"press@example.com"}`

	for _, order := range [][]ApprovalRule{{ask, allow}, {allow, ask}} {
		m := NewApprovalManager(ApprovalsConfig{Enabled: true, Rules: order})
		got, rule := m.ClassifyCall("send_email", input, nil)
		// A narrow allow does NOT carve an exception out of a broad ask. Gating is the
		// recoverable error, so ask wins.
		if got != ToolGated || rule != "ask ext" {
			t.Errorf("ask vs allow (first=%s) = %v/%q, want gated/\"ask ext\"", order[0].Name, got, rule)
		}
	}
	for _, order := range [][]ApprovalRule{{ask, deny}, {deny, ask}} {
		m := NewApprovalManager(ApprovalsConfig{Enabled: true, Rules: order})
		got, rule := m.ClassifyCall("send_email", denied, nil)
		if got != ToolBlocked || rule != "deny press" {
			t.Errorf("ask vs deny (first=%s) = %v/%q, want blocked/\"deny press\"", order[0].Name, got, rule)
		}
	}
}

// TestClassifyCall_InvalidPatternGatesTheTool proves the manager fails CLOSED on a pattern it
// cannot compile. Dropping the rule would turn an operator's "deny" into silent execution, and the
// direction of a dropped rule is unknowable from the framework's side.
//
// core.validateApprovalRules refuses the same config at startup, so this path is reached only by a
// manager built outside config loading. Both layers are required: one stops the operator, the
// other stops the embedder.
func TestClassifyCall_InvalidPatternGatesTheTool(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, Rules: []ApprovalRule{{
		Name: "broken", Tool: "send_email", Field: "to", Pattern: "([unclosed", Action: ApprovalActionAllow,
	}}})

	got, rule := m.ClassifyCall("send_email", `{"to":"anyone@corp.internal"}`, nil)
	if got != ToolGated {
		t.Errorf("uncompilable allow rule = %v, want gated", got)
	}
	if rule != "broken (invalid pattern, gating)" {
		t.Errorf("rule name = %q, want it to say why it gated", rule)
	}
	// It gates its own tool only. A broken rule must not take the whole agent down with it.
	if other, _ := m.ClassifyCall("bash", `{"command":"ls"}`, nil); other != ToolSafe {
		t.Errorf("unrelated tool = %v, want safe", other)
	}
}

// TestClassifyCall_BlockedToolsBeatsAllow pins the documented hard control: an allow rule can lift
// a tool out of gated_tools, never out of blocked_tools. An operator who blocks a tool by name has
// said it never runs, and an argument-aware rule must not be a way around that.
func TestClassifyCall_BlockedToolsBeatsAllow(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{
		Enabled:      true,
		BlockedTools: []string{"send_email"},
		Rules: []ApprovalRule{{
			Name: "allow all", Tool: "send_email", Field: "to", Pattern: ".", Action: ApprovalActionAllow,
		}},
	})
	got, rule := m.ClassifyCall("send_email", `{"to":"zack@corp.internal"}`, nil)
	if got != ToolBlocked {
		t.Errorf("blocked tool with an allow rule = %v, want blocked", got)
	}
	if rule != "" {
		t.Errorf("blocked_tools named rule %q, want empty: no rule decided it", rule)
	}
}

// TestClassifyCall_AllowLiftsAGatedTool is the other half of the ticket: a rule may also say that
// a named-gated tool does NOT need approval for this call. Without it an operator can only widen
// the gate, never narrow it, which is the whole complaint KOP-373 records.
func TestClassifyCall_AllowLiftsAGatedTool(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"send_email"},
		Rules: []ApprovalRule{{
			Name: "internal is fine", Tool: "send_email", Field: "to", Pattern: `@corp\.internal$`, Action: ApprovalActionAllow,
		}},
	})
	if got, rule := m.ClassifyCall("send_email", `{"to":"zack@corp.internal"}`, nil); got != ToolSafe || rule != "internal is fine" {
		t.Errorf("internal recipient = %v/%q, want safe/\"internal is fine\"", got, rule)
	}
	// No rule matches, so the name list still decides.
	if got, rule := m.ClassifyCall("send_email", `{"to":"zack@example.com"}`, nil); got != ToolGated || rule != "" {
		t.Errorf("unmatched call = %v/%q, want gated by the name list with no rule name", got, rule)
	}
}

// TestClassifyCall_UnparseableArgumentsDoNotSkipTheRules proves malformed tool arguments are not a
// way past an invalid-pattern rule. A field rule cannot match a call with no fields, but the
// gating rule still applies to its tool.
func TestClassifyCall_UnparseableArgumentsDoNotSkipTheRules(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{Enabled: true, Rules: []ApprovalRule{{
		Name: "broken", Tool: "send_email", Field: "to", Pattern: "([unclosed", Action: ApprovalActionAsk,
	}}})
	if got, _ := m.ClassifyCall("send_email", "not json at all", nil); got != ToolGated {
		t.Errorf("unparseable arguments = %v, want gated", got)
	}
}

// TestClassifyCall_FieldLookupFollowsEncodingJSON proves a rule written for "to" also decides a
// call whose arguments spell the key "To".
//
// This is a parser differential, and it is the whole rule's weak point. The TOOL reads the same
// arguments with encoding/json, which matches struct tags case-insensitively, so a struct tagged
// `json:"to"` acts on {"To": ...}. An exact map lookup here would see no field, match no rule, and
// let one capital letter walk an external recipient past an "ask" the operator wrote, while the
// mail still went out. The two readings of the same bytes have to agree.
func TestClassifyCall_FieldLookupFollowsEncodingJSON(t *testing.T) {
	m := NewApprovalManager(mailRules())

	for _, args := range []string{
		`{"To":"zack@example.com"}`,
		`{"TO":["zack@example.com"]}`,
		`{"tO":"zack@example.com"}`,
	} {
		if got, rule := m.ClassifyCall("send_email", args, nil); got != ToolGated || rule != "external recipient" {
			t.Errorf("%s = %v/%q, want gated by \"external recipient\"", args, got, rule)
		}
	}

	// A different field is still a different field. Case folding must not turn the rule into a
	// rule about every argument.
	if got, _ := m.ClassifyCall("send_email", `{"subject":"zack@example.com"}`, nil); got != ToolSafe {
		t.Errorf("unrelated field = %v, want safe: the rule is about \"to\"", got)
	}
}

// TestClassifyCall_AllowRequiresEveryRecipientToMatch proves an "allow" rule lifts the gate only
// when EVERY element of a list matches.
//
// "ask" and "deny" match on any element, because one external address makes the whole message
// external. Carrying that semantics into "allow" inverts it: a message to one internal address and
// ten external ones would run with no approval, which is the opposite of what the operator wrote.
// The two directions share a matcher and must not share a default.
func TestClassifyCall_AllowRequiresEveryRecipientToMatch(t *testing.T) {
	m := NewApprovalManager(ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"send_email"},
		Rules: []ApprovalRule{{
			Name: "internal is fine", Tool: "send_email", Field: "to", Pattern: `@corp\.internal$`, Action: ApprovalActionAllow,
		}},
	})

	if got, _ := m.ClassifyCall("send_email", `{"to":["a@corp.internal","b@corp.internal"]}`, nil); got != ToolSafe {
		t.Errorf("all internal = %v, want safe", got)
	}
	if got, _ := m.ClassifyCall("send_email", `{"to":["a@corp.internal","b@example.com"]}`, nil); got != ToolGated {
		t.Errorf("mixed recipients = %v, want gated: one external address makes the message external", got)
	}
	// An empty list satisfies "every element" vacuously, which would make an empty field a way to
	// lift any gate. It must not match.
	if got, _ := m.ClassifyCall("send_email", `{"to":[]}`, nil); got != ToolGated {
		t.Errorf("empty list = %v, want gated: no recipient was checked against the pattern", got)
	}
}

// TestClassifyCall_UnreadableArgumentsFailClosed proves arguments this matcher cannot read gate a
// call rather than skipping the rule.
//
// The tool's own parser may accept what this one rejects, so a disagreement must not decide in the
// permissive direction. A restricting rule gates; a lifting rule does not lift, because the
// framework will not let a rule claim a call is safe on a value it never read.
func TestClassifyCall_UnreadableArgumentsFailClosed(t *testing.T) {
	ask := NewApprovalManager(mailRules())
	for _, args := range []string{
		`not json at all`,
		`["a list, not an object"]`,
	} {
		if got, rule := ask.ClassifyCall("send_email", args, nil); got != ToolGated || rule != "external recipient" {
			t.Errorf("ask rule with args %q = %v/%q, want gated", args, got, rule)
		}
	}
	// A field holding a shape the matcher cannot read is the same case.
	if got, _ := ask.ClassifyCall("send_email", `{"to":{"address":"zack@example.com"}}`, nil); got != ToolGated {
		t.Errorf("unreadable field value = %v, want gated", got)
	}

	allow := NewApprovalManager(ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"send_email"},
		Rules: []ApprovalRule{{
			Name: "internal is fine", Tool: "send_email", Field: "to", Pattern: `@corp\.internal$`, Action: ApprovalActionAllow,
		}},
	})
	if got, _ := allow.ClassifyCall("send_email", `not json at all`, nil); got != ToolGated {
		t.Errorf("allow rule with unreadable args = %v, want gated by the name list", got)
	}
}

// TestClassifyCall_CaseCollidingKeysAreAllTested pins the fix for a parser differential that an
// exact-match-first lookup created.
//
// encoding/json does not prefer the exact key. It assigns every key that matches the field tag, so
// the LAST one in document order wins. A matcher that found "to" and stopped would test
// safe@corp.internal while the tool sent to evil@example.com. The rule must see both values.
//
// The two orders matter because only one of them puts the external address last. Both must gate:
// the framework does not get to be right about only the ordering it happened to imagine.
func TestClassifyCall_CaseCollidingKeysAreAllTested(t *testing.T) {
	m := NewApprovalManager(mailRules())

	for _, args := range []string{
		`{"to":"safe@corp.internal","To":"zack@example.com"}`,
		`{"To":"zack@example.com","to":"safe@corp.internal"}`,
	} {
		got, rule := m.ClassifyCall("send_email", args, nil)
		if got != ToolGated || rule != "external recipient" {
			t.Errorf("args %s = %v/%q, want gated by %q: the tool may read either key",
				args, got, rule, "external recipient")
		}
	}

	// The allow direction must not lift on the internal half of the same call.
	allow := ApprovalsConfig{
		Enabled:    true,
		GatedTools: []string{"send_email"},
		Rules: []ApprovalRule{{
			Name: "internal only", Tool: "send_email", Field: "to",
			Pattern: `@corp\.internal$`, Action: ApprovalActionAllow,
		}},
	}
	a := NewApprovalManager(allow)
	args := `{"to":"safe@corp.internal","To":"zack@example.com"}`
	if got, _ := a.ClassifyCall("send_email", args, nil); got != ToolGated {
		t.Errorf("allow rule on %s = %v, want gated: one case-variant carries an external address", args, got)
	}
}
