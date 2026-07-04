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

// Granting a PRESET (not a base role) also installs the preset's starting tool policy
// for that role — the difference that makes /grant assistant a turnkey onboarding, not
// just an authority label. It must not clobber a policy the operator already customized.
func TestHandleInboundOnboarding_PresetInstallsPolicy(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "preset.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	cfg.Security.AllowlistAuthority = "Operator"
	d := &Daemon{store: store, cfg: &cfg}
	ctx := context.Background()
	opClaim := &pipeline.ChannelClaimContext{
		SenderID: "op1", Platform: "telegram", SenderInAllowlist: true, AllowlistConfigured: true,
	}

	reply := d.handleInboundOnboarding(ctx,
		channel.InboundMessage{Platform: "telegram", SenderID: "op1"},
		opClaim, &channel.OnboardingIntent{Role: "assistant", TargetSender: "newbie"}, "")
	if !strings.Contains(reply, "Granted") || !strings.Contains(reply, "Tool policy") {
		t.Fatalf("preset grant must confirm role + installed policy, got %q", reply)
	}
	pol, err := db.NewRBACRepository(store).GetRoleToolPolicy(ctx, "assistant")
	if err != nil || pol == nil {
		t.Fatalf("assistant preset must install a tool policy: pol=%+v err=%v", pol, err)
	}
	if !pol.DeniesTool("bash") {
		t.Fatalf("assistant preset policy must deny bash, got %+v", pol)
	}
}

// An operator can onboard by the @handle visible in a group chat: the handle is
// resolved against the passive username directory to a concrete sender id, then bound.
// An @handle the bot has never seen is refused explicitly (never granted blind).
func TestHandleInboundOnboarding_ResolvesUsername(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "resolve.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	cfg := core.DefaultConfig()
	cfg.Security.AllowlistAuthority = "Operator"
	d := &Daemon{store: store, cfg: &cfg}
	ctx := context.Background()
	repo := db.NewRBACRepository(store)
	opClaim := &pipeline.ChannelClaimContext{
		SenderID: "op1", Platform: "telegram", SenderInAllowlist: true, AllowlistConfigured: true,
	}

	// Directory has seen @alice -> 42 (from a prior message). /grant @alice binds 42.
	if err := repo.RecordChannelUsername(ctx, "telegram", "@alice", "42"); err != nil {
		t.Fatalf("seed directory: %v", err)
	}
	reply := d.handleInboundOnboarding(ctx,
		channel.InboundMessage{Platform: "telegram", SenderID: "op1"},
		opClaim, &channel.OnboardingIntent{Role: "peer", TargetSender: "@alice"}, "")
	if !strings.Contains(reply, "Granted") {
		t.Fatalf("@alice must resolve and be granted, got %q", reply)
	}
	if n := rbacBindings(t, store, "42"); n != 1 {
		t.Fatalf("grant must bind the RESOLVED id 42, got %d bindings", n)
	}

	// An unseen @handle: refused, nothing written.
	reply = d.handleInboundOnboarding(ctx,
		channel.InboundMessage{Platform: "telegram", SenderID: "op1"},
		opClaim, &channel.OnboardingIntent{Role: "peer", TargetSender: "@ghost"}, "")
	if !strings.Contains(reply, "Refused") || !strings.Contains(reply, "haven't seen") {
		t.Fatalf("unseen @handle must be refused explicitly, got %q", reply)
	}
}
