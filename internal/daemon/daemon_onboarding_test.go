package daemon

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
)

// The /grant gate must resolve authority from the OPERATOR's security config, not
// the hardcoded default. With security.allowlist_authority="Operator", an
// allowlisted sender IS an operator and the grant SUCCEEDS — the exact case DEFECT
// 3 got wrong (the default config resolves an allowlisted sender as Peer, silently
// refusing the bootstrap operator who needs /grant to make the first binding). A
// non-allowlisted sender is refused and writes nothing.
func TestHandleInboundOnboarding_ConfigCorrectGate(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "onboard.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	cfg := core.DefaultConfig()
	cfg.Security.AllowlistAuthority = "Operator" // the operator's own policy
	d := &Daemon{store: store, cfg: &cfg}
	ctx := context.Background()

	// Allowlisted operator -> grant succeeds + binding written.
	opClaim := &pipeline.ChannelClaimContext{
		SenderID: "op1", Platform: "telegram", SenderInAllowlist: true, AllowlistConfigured: true,
	}
	reply := d.handleInboundOnboarding(ctx,
		channel.InboundMessage{Platform: "telegram", SenderID: "op1", ChatID: "c1"},
		opClaim, &channel.OnboardingIntent{Role: "peer", TargetSender: "newbie"}, "")
	if !strings.Contains(reply, "Granted") {
		t.Fatalf("allowlisted operator must be granted (DEFECT 3 lock), got %q", reply)
	}
	if n := rbacBindings(t, store, "newbie"); n != 1 {
		t.Fatalf("grant must create the binding, got %d", n)
	}

	// Non-allowlisted sender -> refused, nothing written.
	extClaim := &pipeline.ChannelClaimContext{
		SenderID: "rando", Platform: "telegram", SenderInAllowlist: false, AllowlistConfigured: true,
	}
	reply = d.handleInboundOnboarding(ctx,
		channel.InboundMessage{Platform: "telegram", SenderID: "rando"},
		extClaim, &channel.OnboardingIntent{Role: "operator", TargetSender: "victim"}, "")
	if !strings.Contains(reply, "Refused") {
		t.Fatalf("non-operator must be refused, got %q", reply)
	}
	if n := rbacBindings(t, store, "victim"); n != 0 {
		t.Fatalf("refused grant must write nothing, got %d bindings", n)
	}
}

// An operator may not target THEMSELVES — a self-grant would pin a config-only
// operator into the RBAC tables, so a later config de-list wouldn't revoke them.
func TestHandleInboundOnboarding_RejectsSelfTarget(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "self.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	cfg.Security.AllowlistAuthority = "Operator"
	d := &Daemon{store: store, cfg: &cfg}

	opClaim := &pipeline.ChannelClaimContext{
		SenderID: "op1", Platform: "telegram", SenderInAllowlist: true, AllowlistConfigured: true,
	}
	reply := d.handleInboundOnboarding(context.Background(),
		channel.InboundMessage{Platform: "telegram", SenderID: "op1"},
		opClaim, &channel.OnboardingIntent{Role: "operator", TargetSender: "op1"}, "")
	if !strings.Contains(reply, "yourself") {
		t.Fatalf("operator self-target must be refused, got %q", reply)
	}
	if n := rbacBindings(t, store, "op1"); n != 0 {
		t.Fatalf("self-target must write nothing, got %d bindings", n)
	}
}

func rbacBindings(t *testing.T, store *db.Store, sender string) int {
	t.Helper()
	var n int
	if err := store.QueryRowContext(context.Background(),
		`SELECT COUNT(*) FROM rbac_identity_bindings WHERE channel='telegram' AND sender_id=?`,
		sender).Scan(&n); err != nil {
		t.Fatalf("count bindings: %v", err)
	}
	return n
}
