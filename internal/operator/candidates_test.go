package operator

import "testing"

// TestParseChannelScopeKey covers the real session scope_key shapes: the
// canonical "platform:id" (pipeline_stages_synthesis.go builds Platform+":"+id),
// the scope-mode-prefixed "peer:platform:id", and the non-operator scopes
// (agency/api/a2a/agent) which must NOT be treated as channel identities.
func TestParseChannelScopeKey(t *testing.T) {
	cases := []struct {
		scopeKey     string
		wantOK       bool
		wantPlatform string
		wantSenderID string
	}{
		{"telegram:1000000001", true, "telegram", "1000000001"},
		{"peer:telegram:1000000001", true, "telegram", "1000000001"},
		{"discord:12345", true, "discord", "12345"},
		{"group:whatsapp:447700900000", true, "whatsapp", "447700900000"},
		{"email:jon@example.com", true, "email", "jon@example.com"},
		{"agency:004b002d65f2264bac52d79be29ed70a", false, "", ""},
		{"api:sessionid", false, "", ""},
		{"a2a:peerid", false, "", ""},
		{"agent", false, "", ""},
		{"", false, "", ""},
	}
	for _, c := range cases {
		platform, senderID, ok := ParseChannelScopeKey(c.scopeKey)
		if ok != c.wantOK || platform != c.wantPlatform || senderID != c.wantSenderID {
			t.Errorf("ParseChannelScopeKey(%q) = (%q,%q,%v); want (%q,%q,%v)",
				c.scopeKey, platform, senderID, ok, c.wantPlatform, c.wantSenderID, c.wantOK)
		}
	}
}

// TestRankCandidates aggregates by (platform,senderID) and ranks by activity, so
// the operator's most-active channel identity surfaces first for the claim flow.
// Non-channel scopes are dropped.
func TestRankCandidates(t *testing.T) {
	rows := []ScopeKeyActivity{
		{ScopeKey: "telegram:1000000001", Sessions: 5, LastActive: "2026-06-17"},
		{ScopeKey: "peer:telegram:1000000001", Sessions: 3, LastActive: "2026-06-16"},
		{ScopeKey: "discord:111", Sessions: 1, LastActive: "2026-06-10"},
		{ScopeKey: "agency:hash", Sessions: 99, LastActive: "2026-06-17"},
	}
	got := RankCandidates(rows)
	if len(got) != 2 {
		t.Fatalf("want 2 candidates (agency dropped), got %d: %+v", len(got), got)
	}
	// telegram aggregates 5+3=8 sessions -> ranks first over discord (1).
	if got[0].Platform != "telegram" || got[0].SenderID != "1000000001" || got[0].Sessions != 8 {
		t.Errorf("top candidate = %+v; want telegram/1000000001/8 sessions", got[0])
	}
	if got[1].Platform != "discord" {
		t.Errorf("second candidate = %+v; want discord", got[1])
	}
}
