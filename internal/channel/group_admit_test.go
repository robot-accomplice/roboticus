package channel

import "testing"

func TestParseGroupAdmit(t *testing.T) {
	if ok, _ := ParseGroupAdmit("/admit"); !ok {
		t.Error("/admit must be recognized")
	}
	if ok, usage := ParseGroupAdmit("/admit extra args"); !ok || usage == "" {
		t.Errorf("/admit with stray args must be a command with usage text, got ok=%v usage=%q", ok, usage)
	}
	if ok, _ := ParseGroupAdmit("hello there"); ok {
		t.Error("a normal message must not be an /admit command")
	}
	if ok, _ := ParseGroupAdmit("/grant assistant @alice"); ok {
		t.Error("/grant must not be parsed as /admit")
	}
}

// isChatAllowed must admit a chat the live checker approves (F18) even when it is not in the
// static allowlist and DenyOnEmpty is set, while still denying an un-admitted chat.
func TestTelegramAdapter_AdmittedChatPassesGate(t *testing.T) {
	adapter := NewTelegramAdapter(TelegramConfig{AllowedChatIDs: nil, DenyOnEmpty: true})

	// No checker + empty allowlist + DenyOnEmpty -> denied.
	if adapter.isChatAllowed(-100999) {
		t.Fatal("with DenyOnEmpty and no admission, an unknown chat must be denied")
	}

	adapter.SetChatAdmissionChecker(func(scopeID string) bool { return scopeID == "-100123" })
	if !adapter.isChatAllowed(-100123) {
		t.Error("an admitted chat must pass the gate")
	}
	if adapter.isChatAllowed(-100999) {
		t.Error("a non-admitted chat must still be denied under DenyOnEmpty")
	}
}
