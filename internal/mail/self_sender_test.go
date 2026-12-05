package mail

import "testing"

// The agent must never take its own mail as inbound. On 2026-12-05 the local instance listed its
// own from_address in allowed_senders. Each email-channel reply went back to that address, the
// poller delivered it as a new message, and the agent replied again: a loop every 4 to 6 minutes
// (session 14bdbb64, 10:36, 10:40, 10:46). The allowlist is the operator's policy; refusing the
// agent's own address is a correctness check, so it holds whatever the allowlist says.
func TestOwnAddressIsNeverAnAllowedSender(t *testing.T) {
	own := "duncan@example.com"
	for name, cfg := range map[string]Config{
		"listed in the allowlist": {FromAddress: own, AllowedSenders: []string{own, "jon@example.com"}},
		"empty allowlist, open":   {FromAddress: own},
	} {
		svc := NewService(cfg)
		for _, from := range []string{own, "DUNCAN@example.com", "Duncan <duncan@example.com>"} {
			if svc.isSenderAllowed(from) {
				t.Errorf("%s: mail from the agent's own address %q was allowed in", name, from)
			}
		}
	}
	// Control: the check removes only the agent's own address.
	svc := NewService(Config{FromAddress: own, AllowedSenders: []string{own, "jon@example.com"}})
	if !svc.isSenderAllowed("Jon <jon@example.com>") {
		t.Error("an allowed sender other than the agent was refused")
	}
}
