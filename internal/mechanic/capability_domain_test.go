package mechanic

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/mcp"
	"roboticus/internal/oauth"
)

// fakeSecrets is a keystore stand-in. It exists so the "no keystore" case is testable as a distinct
// outcome from "keystore present, grant absent" -- two situations a detector must not conflate.
type fakeSecrets struct {
	unlocked bool
	values   map[string]string
}

func (f *fakeSecrets) IsUnlocked() bool { return f.unlocked }
func (f *fakeSecrets) GetOrEmpty(name string) string {
	return f.values[name]
}

func capabilityFixture(t *testing.T, turns int) (*db.Store, *core.Config, context.Context) {
	t.Helper()
	store, err := db.Open(t.TempDir() + "/cap.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()

	if turns > 0 {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO sessions (id, agent_id, scope_key, status, created_at, updated_at)
			 VALUES ('s1','a1','k','active', datetime('now'), datetime('now'))`); err != nil {
			t.Fatalf("seed session: %v", err)
		}
		for i := 0; i < turns; i++ {
			if _, err := store.ExecContext(ctx,
				`INSERT INTO turns (id, session_id, created_at) VALUES (?, 's1', datetime('now'))`,
				db.NewID()); err != nil {
				t.Fatalf("seed turn: %v", err)
			}
		}
	}
	cfg := core.DefaultConfig()
	return store, &cfg, ctx
}

func grantJSON(t *testing.T, expiresAt time.Time) string {
	t.Helper()
	b, err := json.Marshal(oauth.OAuthToken{AccessToken: "tok", TokenType: "bearer", ExpiresAt: expiresAt})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func summaries(r DomainReport) string {
	var b strings.Builder
	for _, a := range r.Proposed {
		b.WriteString(a.Summary)
		b.WriteString("\n")
	}
	return b.String()
}

// An EXPIRED OAuth grant is the archetypal silent capability loss: the server's tools stay
// registered and advertised to the model, and nothing fails until the agent reaches for one
// mid-task -- at which point it fails as a tool error the model has to interpret.
func TestCapability_ExpiredOAuthGrantIsReported(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, 0)
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: true, OAuth: true}}
	secrets := &fakeSecrets{unlocked: true, values: map[string]string{
		mcp.MCPOAuthTokenKey("notion"): grantJSON(t, time.Now().Add(-1*time.Hour)),
	}}

	report, err := (capabilityDomain{store: store, cfg: cfg, keystore: secrets}).Repair(ctx, false)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	a := report.Detail.(CapabilityAnalysis)
	if len(a.ExpiredGrants) != 1 || a.ExpiredGrants[0] != "notion" {
		t.Errorf("ExpiredGrants = %v, want [notion]", a.ExpiredGrants)
	}
	if !strings.Contains(summaries(report), "EXPIRED") {
		t.Errorf("the finding does not say the grant expired:\n%s", summaries(report))
	}
}

// A VALID grant must be silent. A detector that fires on healthy systems trains the operator to
// ignore it, which is worse than no detector.
func TestCapability_ValidGrantIsSilent(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, 0)
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: true, OAuth: true}}
	secrets := &fakeSecrets{unlocked: true, values: map[string]string{
		mcp.MCPOAuthTokenKey("notion"): grantJSON(t, time.Now().Add(24*time.Hour)),
	}}

	report, _ := (capabilityDomain{store: store, cfg: cfg, keystore: secrets}).Repair(ctx, false)
	a := report.Detail.(CapabilityAnalysis)
	if len(a.ExpiredGrants) != 0 || len(a.MissingGrants) != 0 {
		t.Errorf("a valid grant produced findings: expired=%v missing=%v", a.ExpiredGrants, a.MissingGrants)
	}
	if a.GrantsChecked != 1 {
		t.Errorf("GrantsChecked = %d, want 1: the grant must be recorded as CHECKED, or 'no findings' cannot be told apart from 'never looked'", a.GrantsChecked)
	}
}

// Standard 3: skip rather than guess. With no keystore, every grant would look missing -- a wall of
// false findings that buries the real ones. GrantsChecked staying 0 is what tells the operator the
// checks did not run, rather than that they passed.
func TestCapability_NoKeystoreDeclinesRatherThanReportingEveryGrantMissing(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, 0)
	cfg.MCP.Servers = []core.MCPServerEntry{
		{Name: "notion", Enabled: true, OAuth: true},
		{Name: "linear", Enabled: true, OAuth: true},
	}

	for _, ks := range []CapabilitySecrets{nil, &fakeSecrets{unlocked: false}} {
		report, _ := (capabilityDomain{store: store, cfg: cfg, keystore: ks}).Repair(ctx, false)
		a := report.Detail.(CapabilityAnalysis)
		if len(a.MissingGrants) != 0 {
			t.Errorf("keystore=%v: reported %v as missing without being able to read any grant", ks, a.MissingGrants)
		}
		if a.GrantsChecked != 0 {
			t.Errorf("keystore=%v: GrantsChecked = %d, want 0 so the report cannot be read as 'all grants fine'", ks, a.GrantsChecked)
		}
	}
}

// An MCP server whose tools have never been called on a MATURE instance is configured and not
// actually reachable -- the silent tool-surface shrink. Evidence is tool_calls: MCP tools register
// as mcp__<server>__<tool>, so a server that has contributed anything leaves rows carrying its name.
func TestCapability_InertMCPServerIsReportedOnlyWhenMature(t *testing.T) {
	// Young instance: silent, however inert the server looks.
	store, cfg, ctx := capabilityFixture(t, 2)
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: true}}
	report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	if a := report.Detail.(CapabilityAnalysis); len(a.InertMCP) != 0 {
		t.Errorf("a young instance reported %v as inert: a fresh install must not be a wall of findings", a.InertMCP)
	}

	// Mature instance, still no calls: now it is evidence.
	store2, cfg2, ctx2 := capabilityFixture(t, capabilityMaturityTurns)
	cfg2.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: true}}
	report2, _ := (capabilityDomain{store: store2, cfg: cfg2}).Repair(ctx2, false)
	a2 := report2.Detail.(CapabilityAnalysis)
	if len(a2.InertMCP) != 1 || a2.InertMCP[0] != "notion" {
		t.Errorf("InertMCP = %v on a mature instance with no calls, want [notion]", a2.InertMCP)
	}
}

// ...and a server that IS being used stays silent. Without this, the test above passes for a check
// that reports every server unconditionally.
func TestCapability_UsedMCPServerIsSilent(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, capabilityMaturityTurns)
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: true}}

	var turnID string
	if err := store.QueryRowContext(ctx, `SELECT id FROM turns LIMIT 1`).Scan(&turnID); err != nil {
		t.Fatalf("read turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES (?, ?, 'mcp__notion__search', '{}', 'success', datetime('now'))`,
		db.NewID(), turnID); err != nil {
		t.Fatalf("seed tool_call: %v", err)
	}

	report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	if a := report.Detail.(CapabilityAnalysis); len(a.InertMCP) != 0 {
		t.Errorf("a server with recorded tool calls was reported inert: %v", a.InertMCP)
	}
}

// A live /admit grant on a channel that is no longer configured is a door left open in the dark:
// re-enabling that channel silently restores access the operator has not thought about since.
func TestCapability_OrphanedAdmissionIsReported(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, 0)
	// Signal is admitted but NOT configured; telegram is both.
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
	for _, ch := range []string{"signal", "telegram"} {
		if err := db.NewRBACRepository(store).AdmitChat(ctx, ch, "chat-1", "operator"); err != nil {
			t.Fatalf("admit %s: %v", ch, err)
		}
	}

	report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	a := report.Detail.(CapabilityAnalysis)
	if len(a.OrphanedAdmits) != 1 || a.OrphanedAdmits[0] != "signal" {
		t.Errorf("OrphanedAdmits = %v, want [signal]: telegram IS configured and must not be reported", a.OrphanedAdmits)
	}
	// It must PROPOSE, never carry a key that could revoke. Deciding an admission is stale is the
	// judgement of the person who granted it.
	for _, act := range report.Proposed {
		if act.Key != "" {
			t.Errorf("an admission finding carries an apply key (%q): the mechanic must not revoke an operator's access grants", act.Key)
		}
	}
}

// The API carries the agent's full control surface, so a non-loopback bind is a posture the operator
// should have chosen rather than inherited. It ADVISES: binding to a LAN address is legitimate, and
// the framework's job is to make sure the choice was made, not to override it.
func TestCapability_NonLoopbackBindIsReportedAsPostureNotDefect(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, 0)
	cfg.Server.Bind = "0.0.0.0:8080"

	report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	a := report.Detail.(CapabilityAnalysis)
	if a.ExposedBind != "0.0.0.0:8080" {
		t.Errorf("ExposedBind = %q, want the configured bind", a.ExposedBind)
	}
	if !strings.Contains(summaries(report), "not loopback") {
		t.Errorf("the finding does not explain what is exposed:\n%s", summaries(report))
	}
}

// Loopback binds must be silent, in every form an operator writes them. A bare "::1" is the case
// that matters most (KOP-429): splitting at the last colon read it as host "::" with port "1",
// which reported the IPv6 loopback as exposed. An empty bind listens on all interfaces and is NOT
// loopback (KOP-462), so it is tested separately below.
func TestCapability_LoopbackBindsAreSilent(t *testing.T) {
	for _, bind := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "127.0.0.1", "::1", "127.0.0.2"} {
		store, cfg, ctx := capabilityFixture(t, 0)
		cfg.Server.Bind = bind
		report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
		if a := report.Detail.(CapabilityAnalysis); a.ExposedBind != "" {
			t.Errorf("bind %q was reported as exposed", bind)
		}
	}
}

// Empty bind listens on every interface (net.JoinHostPort("", port) == ":port"), matching the
// boot advisory's netguard.IsLoopbackHost("") == false verdict (KOP-462).
func TestCapability_EmptyBindIsReportedAsExposed(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, 0)
	cfg.Server.Bind = ""
	report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	a := report.Detail.(CapabilityAnalysis)
	if a.ExposedBind == "" {
		t.Fatal("empty server.bind must be reported as exposed, not silent")
	}
	if !strings.Contains(summaries(report), "not loopback") {
		t.Errorf("expected non-loopback posture summary, got:\n%s", summaries(report))
	}
}

// A DISABLED server is not a capability the operator expects to work, so it must produce nothing --
// neither a grant finding nor an inert-tools finding.
func TestCapability_DisabledServersProduceNoFindings(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, capabilityMaturityTurns)
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: false, OAuth: true}}
	secrets := &fakeSecrets{unlocked: true, values: map[string]string{}}

	report, _ := (capabilityDomain{store: store, cfg: cfg, keystore: secrets}).Repair(ctx, false)
	a := report.Detail.(CapabilityAnalysis)
	if len(a.MissingGrants) != 0 || len(a.InertMCP) != 0 || a.GrantsChecked != 0 {
		t.Errorf("a disabled server produced findings: missing=%v inert=%v checked=%d", a.MissingGrants, a.InertMCP, a.GrantsChecked)
	}
}

// The domain is analysis-only: apply=true must still change nothing. Every finding here is either a
// security grant or an operator posture decision, and neither is the mechanic's to act on.
func TestCapability_ApplyChangesNothing(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, capabilityMaturityTurns)
	cfg.MCP.Servers = []core.MCPServerEntry{{Name: "notion", Enabled: true}}
	if err := db.NewRBACRepository(store).AdmitChat(ctx, "signal", "chat-1", "operator"); err != nil {
		t.Fatalf("admit: %v", err)
	}

	report, err := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, true)
	if err != nil {
		t.Fatalf("repair: %v", err)
	}
	if len(report.Applied) != 0 {
		t.Errorf("the capability domain applied %d action(s); it must only propose", len(report.Applied))
	}
	var admits int
	if err := store.QueryRowContext(ctx, `SELECT COUNT(*) FROM rbac_admitted_chats`).Scan(&admits); err != nil {
		t.Fatal(err)
	}
	if admits != 1 {
		t.Errorf("an admission was revoked by an apply run: %d remain, want 1", admits)
	}
}

// The LIKE prefix must be ESCAPED, and this is the case that proves it.
//
// `_` is a single-character WILDCARD in SQL LIKE, and an MCP tool prefix is nothing but underscores.
// With servers "a" and "ab", the unescaped pattern `mcp__a__%` matches `mcp__ab__search` -- so a
// server that has never been called looks USED because a similarly-named sibling is busy, and the
// finding never fires. A false NEGATIVE, which is the direction that costs something: the operator
// is told a broken capability is fine.
//
// This is the same defect that corrupted the turn-efficiency read/act split (KOP-116 (#350)). It recurs
// because the pattern reads as a literal.
func TestCapability_InertProbeEscapesTheLikeWildcard(t *testing.T) {
	store, cfg, ctx := capabilityFixture(t, capabilityMaturityTurns)
	cfg.MCP.Servers = []core.MCPServerEntry{
		{Name: "a", Enabled: true},  // never called
		{Name: "ab", Enabled: true}, // busy
	}

	var turnID string
	if err := store.QueryRowContext(ctx, `SELECT id FROM turns LIMIT 1`).Scan(&turnID); err != nil {
		t.Fatalf("read turn: %v", err)
	}
	if _, err := store.ExecContext(ctx,
		`INSERT INTO tool_calls (id, turn_id, tool_name, input, status, created_at)
		 VALUES (?, ?, 'mcp__ab__search', '{}', 'success', datetime('now'))`,
		db.NewID(), turnID); err != nil {
		t.Fatalf("seed tool_call: %v", err)
	}

	report, _ := (capabilityDomain{store: store, cfg: cfg}).Repair(ctx, false)
	a := report.Detail.(CapabilityAnalysis)

	if len(a.InertMCP) != 1 || a.InertMCP[0] != "a" {
		t.Errorf("InertMCP = %v, want [a]: server \"a\" has no calls of its own, and an unescaped LIKE "+
			"underscore lets \"ab\"'s traffic make it look used", a.InertMCP)
	}
}
