package mechanic

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"sort"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/db"
	"roboticus/internal/llm"
	"roboticus/internal/mcp"
	"roboticus/internal/netguard"
	"roboticus/internal/oauth"
)

// DomainCapability detects a configured EXTERNAL capability that cannot currently work.
//
// WHY THIS DOMAIN EXISTS (KOP-94 (#328), the four security-adjacent coverage gaps):
//
// The wiring domain already asks "is this feature enabled and has it ever run?" -- one question, per
// global config flag, against one evidence table. That shape does not fit a capability configured
// PER INSTANCE (this MCP server, that channel), and it cannot see the failure that matters most
// here: something that worked and stopped.
//
//	oauth   -- an expired grant surfaces only when its tool is next called
//	mcp     -- a registered server that no longer responds silently shrinks the tool surface
//	channel -- an admission granted on a channel the operator has since turned off
//	api     -- a bind address that does not match the operator's posture
//
// Every one of those is invisible until the moment it costs something, and every one is answerable
// from state already recorded: the keystore, the config, tool_calls, rbac_admitted_chats.
//
// The six standards this had to meet, from the wiring domain's own hard-won list:
//
//  1. GROUNDED in recorded state with a named evidence source, so a finding is reproducible by hand.
//  2. MATURITY-GATED where "never happened" is the signal, so a fresh install is not a wall of
//     false findings.
//  3. SKIPPED, not guessed, when a needed fact is unavailable -- no keystore means the OAuth checks
//     do not run at all, rather than reporting every grant as missing.
//  4. ARCHIVE, never delete. This domain proposes only; it removes nothing.
//  5. Analysis genuinely READ-ONLY.
//  6. No model calls of any kind. Every check here is a query.
const DomainCapability = "capability"

// capabilityDomain answers one question per configured external capability: can it work right now?
type capabilityDomain struct {
	store *db.Store
	cfg   *core.Config
	// keystore is the OPTIONAL secret source. Nil disables the OAuth checks entirely rather than
	// reporting every grant as missing, which is standard 3: a check that cannot see its evidence
	// must decline, not guess.
	keystore CapabilitySecrets
	// liveProfile and profileRoots come from the same resolution the daemon launches with, so the
	// question "would anything ever adopt this browser again?" is answered against the profile the
	// instance will actually use rather than a second guess at it.
	liveProfile  string
	profileRoots []string
	// liveEmbeddingTier is the OPTIONAL live tier (Deps.LiveEmbeddingTier). When set, the embedder
	// check reads it and does not probe.
	liveEmbeddingTier func() llm.EmbeddingTier
}

// CapabilitySecrets is the narrow keystore slice this domain needs. Declared consumer-side so the
// mechanic does not depend on the keystore's construction or unlock lifecycle.
type CapabilitySecrets interface {
	IsUnlocked() bool
	GetOrEmpty(name string) string
}

func (d capabilityDomain) Name() string   { return DomainCapability }
func (d capabilityDomain) Tier() RiskTier { return TierProposeOnly }

// CapabilityAnalysis is the typed Detail: the state picture behind the findings.
type CapabilityAnalysis struct {
	InstanceTurns int  `json:"instance_turns"`
	Mature        bool `json:"mature"`
	// GrantsChecked is 0 when no keystore was available, which distinguishes "no expired grants"
	// from "grants were never looked at" -- two very different reports.
	GrantsChecked  int      `json:"grants_checked"`
	ExpiredGrants  []string `json:"expired_grants,omitempty"`
	MissingGrants  []string `json:"missing_grants,omitempty"`
	InertMCP       []string `json:"inert_mcp_servers,omitempty"`
	OrphanedAdmits []string `json:"orphaned_admissions,omitempty"`
	ExposedBind    string   `json:"exposed_bind,omitempty"`
	// SpeechBackendsChecked / MailboxesChecked carry the same "looked, and found nothing" vs
	// "never looked" distinction as GrantsChecked: a cloud speech backend and a locked keystore
	// both mean the check declined rather than passed.
	SpeechBackendsChecked int `json:"speech_backends_checked"`
	MailboxesChecked      int `json:"mailboxes_checked"`
	// BrowserPIDsChecked counts launch records that actually named a PID. A legacy marker records
	// none, so 0 means "no browser launch is traceable here", not "no browser is stranded".
	BrowserPIDsChecked  int   `json:"browser_pids_checked"`
	StrandedBrowserPIDs []int `json:"stranded_browser_pids,omitempty"`
	// WalletChecked is false when no wallet file exists, which is the ordinary state of an
	// instance that does not use one -- distinct from a wallet that was examined and found sound.
	WalletChecked bool `json:"wallet_checked"`
	// FFmpegChecked is false when neither voice nor camera is enabled, which is the ordinary state
	// of an instance that needs no capture -- distinct from ffmpeg being checked and found fine.
	FFmpegChecked bool `json:"ffmpeg_checked"`
	// EmbedderChecked is false when no embedder is configured, which is the ordinary state of an
	// instance running on the intended n-gram floor -- distinct from a configured semantic embedder
	// being probed and found live (or found dropped to the floor).
	EmbedderChecked bool `json:"embedder_checked"`
	// SpeechAuthChecked is false unless voice is on AND macos_speech is the selected transcriber,
	// which is the only state where the recognizer's authorization is this check's concern --
	// distinct from the helper's status being probed and found granted.
	SpeechAuthChecked bool `json:"speech_auth_checked"`
}

// capabilityMaturityTurns is the recorded-turn count past which "has never happened" becomes
// evidence rather than a young instance. It matches the wiring domain's threshold deliberately: two
// detectors disagreeing about what "mature" means would report the same instance differently.
const capabilityMaturityTurns = wiringMaturityTurns

func (d capabilityDomain) Repair(ctx context.Context, apply bool) (DomainReport, error) {
	report := DomainReport{Domain: d.Name(), Tier: d.Tier()}
	if d.store == nil || d.cfg == nil {
		return report, nil
	}
	analysis := CapabilityAnalysis{}

	turns, err := recordedTurnCount(ctx, d.store)
	if err != nil {
		report.Err = fmt.Errorf("capability domain: instance maturity probe failed: %w", err)
		return report, report.Err
	}
	analysis.InstanceTurns = turns
	analysis.Mature = analysis.InstanceTurns >= capabilityMaturityTurns

	d.checkOAuthGrants(&report, &analysis)
	d.checkInertMCPServers(ctx, &report, &analysis)
	d.checkOrphanedAdmissions(ctx, &report, &analysis)
	d.checkBindPosture(&report, &analysis)
	d.checkLocalSpeechBackends(ctx, &report, &analysis)
	d.checkMacOSSpeechAuthorization(ctx, &report, &analysis)
	d.checkFFmpegCapture(&report, &analysis)
	d.checkEmbedderTier(ctx, &report, &analysis)
	d.checkControllerSidecar(&report, &analysis)
	d.checkMailCredentials(&report, &analysis)
	d.checkStrandedBrowsers(&report, &analysis, d.liveProfile, d.profileRoots)
	d.checkWalletReadiness(&report, &analysis)

	report.Detail = analysis
	return report, nil
}

// checkControllerSidecar reports when models.controller.enable is true but the bundled
// llama-server binary is missing or not executable, so the shadow controller cannot start.
func (d capabilityDomain) checkControllerSidecar(report *DomainReport, _ *CapabilityAnalysis) {
	if _, enabled := llm.EffectiveControllerHost(d.cfg); !enabled {
		return
	}
	binPath := llm.SidecarBinaryPath(d.cfg)
	if _, err := llm.EnsureSidecarBinaryExecutable(binPath); err != nil {
		report.Proposed = append(report.Proposed, Action{
			Summary:     fmt.Sprintf("models.controller is enabled but the bundled llama-server binary at %q is unavailable: %v", binPath, err),
			Remediation: "run `roboticus models provision-embedder` to provision llama-server, or set models.controller.enable = false",
		})
	}
}

// checkOAuthGrants reports MCP servers whose OAuth grant is missing or expired.
//
// An expired grant is the archetypal silent capability loss: nothing fails until the agent reaches
// for that server's tool mid-task, and then it fails as a tool error the model has to interpret.
// The grant's expiry is recorded in the token itself, so this needs no probe and no network.
func (d capabilityDomain) checkOAuthGrants(report *DomainReport, a *CapabilityAnalysis) {
	if d.keystore == nil || !d.keystore.IsUnlocked() {
		// Standard 3: decline rather than guess. Without the keystore every grant would look
		// missing, which would bury a real finding under a wall of false ones.
		return
	}
	for _, srv := range d.cfg.MCP.Servers {
		if !srv.Enabled || !srv.OAuth {
			continue
		}
		a.GrantsChecked++
		raw := d.keystore.GetOrEmpty(mcp.MCPOAuthTokenKey(srv.Name))
		if strings.TrimSpace(raw) == "" {
			a.MissingGrants = append(a.MissingGrants, srv.Name)
			report.Proposed = append(report.Proposed, Action{
				Summary: fmt.Sprintf("MCP server %q is enabled with oauth=true but has no stored grant, so every one of its tools fails at call time", srv.Name),
				Remediation: fmt.Sprintf("run `roboticus mcp authorize %s` to complete the OAuth flow, or set oauth=false if the server does not need it",
					srv.Name),
			})
			continue
		}
		var tok oauth.OAuthToken
		if err := json.Unmarshal([]byte(raw), &tok); err != nil {
			// A grant that cannot be parsed is a grant that cannot be used, and saying "malformed"
			// is more actionable than silently treating it as absent.
			report.Proposed = append(report.Proposed, Action{
				Summary:     fmt.Sprintf("MCP server %q has a stored OAuth grant that does not parse: %v", srv.Name, err),
				Remediation: fmt.Sprintf("re-authorize with `roboticus mcp authorize %s`", srv.Name),
			})
			continue
		}
		if tok.IsExpired() {
			a.ExpiredGrants = append(a.ExpiredGrants, srv.Name)
			report.Proposed = append(report.Proposed, Action{
				Summary: fmt.Sprintf("MCP server %q has an EXPIRED OAuth grant (expired %s); its tools are registered but every call will fail auth",
					srv.Name, tok.ExpiresAt.UTC().Format("2006-01-02 15:04Z")),
				Remediation: fmt.Sprintf("re-authorize with `roboticus mcp authorize %s`; a refresh token, if the server issued one, is used automatically on the next connect",
					srv.Name),
			})
		}
	}
	sort.Strings(a.ExpiredGrants)
	sort.Strings(a.MissingGrants)
}

// checkInertMCPServers reports enabled servers whose tools have never been called on a mature
// instance.
//
// Evidence is tool_calls: MCP tools register under the namespaced form mcp__<server>__<tool>, so a
// server that has contributed anything leaves rows carrying its name. Zero rows across a mature
// instance means the server is configured and its tool surface is not actually reachable -- the
// silent shrink this gap describes.
func (d capabilityDomain) checkInertMCPServers(ctx context.Context, report *DomainReport, a *CapabilityAnalysis) {
	if !a.Mature {
		return
	}
	for _, srv := range d.cfg.MCP.Servers {
		if !srv.Enabled {
			continue
		}
		// The registry sanitizes "__" out of the server segment, so the recorded prefix is derived
		// the same way rather than assumed from the raw config name.
		prefix := "mcp__" + strings.ReplaceAll(strings.TrimSpace(srv.Name), "__", "_") + "__"
		var n int
		if err := d.store.QueryRowContext(ctx,
			`SELECT COUNT(*) FROM tool_calls WHERE tool_name LIKE ? ESCAPE '\'`,
			escapeLikePrefix(prefix)+"%").Scan(&n); err != nil {
			report.Failed = append(report.Failed, Action{
				Summary: fmt.Sprintf("probe MCP server %q usage", srv.Name),
				Error:   err.Error(),
			})
			continue
		}
		if n > 0 {
			continue
		}
		a.InertMCP = append(a.InertMCP, srv.Name)
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("MCP server %q is enabled but not one of its tools has ever been called across %d recorded turns",
				srv.Name, a.InstanceTurns),
			Remediation: fmt.Sprintf("check the server is reachable (`roboticus mcp status`); if it is intentionally idle, disable it so the tool surface reflects reality. Evidence: zero tool_calls rows with tool_name LIKE '%s%%'.",
				prefix),
		})
	}
	sort.Strings(a.InertMCP)
}

// checkOrphanedAdmissions reports live /admit grants on channels that are no longer configured.
//
// This is the security-adjacent half of the channel gap. An admission is an access grant, and one
// that outlives the channel it was granted on is a door left open in the dark: re-enabling that
// channel silently restores access the operator has not thought about since.
func (d capabilityDomain) checkOrphanedAdmissions(ctx context.Context, report *DomainReport, a *CapabilityAnalysis) {
	rows, err := d.store.QueryContext(ctx,
		`SELECT channel, COUNT(*) FROM rbac_admitted_chats GROUP BY channel`)
	if err != nil {
		report.Failed = append(report.Failed, Action{Summary: "probe admitted chats", Error: err.Error()})
		return
	}
	defer func() { _ = rows.Close() }()

	configured := configuredChannelNames(d.cfg)
	type orphan struct {
		channel string
		count   int
	}
	var orphans []orphan
	for rows.Next() {
		var ch string
		var n int
		if err := rows.Scan(&ch, &n); err != nil {
			continue
		}
		if configured[strings.ToLower(strings.TrimSpace(ch))] {
			continue
		}
		orphans = append(orphans, orphan{ch, n})
	}
	if err := rows.Err(); err != nil {
		report.Failed = append(report.Failed, Action{Summary: "read admitted chats", Error: err.Error()})
		return
	}
	sort.Slice(orphans, func(i, j int) bool { return orphans[i].channel < orphans[j].channel })
	for _, o := range orphans {
		a.OrphanedAdmits = append(a.OrphanedAdmits, o.channel)
		report.Proposed = append(report.Proposed, Action{
			// No key: the mechanic must not revoke an operator's access grants on its own. Deciding
			// that an admission is stale is exactly the judgement that belongs to the person who
			// granted it.
			Summary: fmt.Sprintf("%d live /admit grant(s) exist for channel %q, which is not configured or not enabled: re-enabling that channel would silently restore access",
				o.count, o.channel),
			Remediation: fmt.Sprintf("review with `roboticus admit list %s` and revoke what should not survive, or re-enable the channel deliberately", o.channel),
		})
	}
}

// checkBindPosture reports an API bound to a non-loopback address.
//
// It ADVISES; it does not forbid. Binding to a LAN or public interface is a legitimate deployment
// choice, and the framework's job is to make sure the operator knows they made it -- not to override
// it. What it must never be is invisible: the API carries the agent's full control surface.
func (d capabilityDomain) checkBindPosture(report *DomainReport, a *CapabilityAnalysis) {
	bind := strings.TrimSpace(d.cfg.Server.Bind)
	if isLoopbackBind(bind) {
		return
	}
	exposed := bind
	if exposed == "" {
		exposed = "(empty: all interfaces)"
	}
	a.ExposedBind = exposed
	report.Proposed = append(report.Proposed, Action{
		Summary: fmt.Sprintf("the API is bound to %q, which is not loopback: the agent's full control surface is reachable from the network", exposed),
		Remediation: "if that is deliberate, nothing to do -- this is a posture notice, not a defect. " +
			"If not, set server.bind to 127.0.0.1. Anything reachable here can drive the agent, so an " +
			"exposed bind should be a decision rather than a default nobody revisited.",
	})
}

// configuredChannelNames returns the channel names that are configured AND enabled, lowercased.
func configuredChannelNames(cfg *core.Config) map[string]bool {
	out := map[string]bool{}
	if cfg == nil {
		return out
	}
	if c := cfg.Channels.Telegram; c != nil && c.Enabled {
		out["telegram"] = true
	}
	if c := cfg.Channels.Discord; c != nil && c.Enabled {
		out["discord"] = true
	}
	if c := cfg.Channels.Slack; c != nil && c.Enabled {
		out["slack"] = true
	}
	if c := cfg.Channels.Signal; c != nil && c.Enabled {
		out["signal"] = true
	}
	if c := cfg.Channels.WhatsApp; c != nil && c.Enabled {
		out["whatsapp"] = true
	}
	if c := cfg.Channels.Email; c != nil && c.Enabled {
		out["email"] = true
	}
	if cfg.Matrix.Enabled {
		out["matrix"] = true
	}
	return out
}

// isLoopbackBind reports whether a bind address keeps the API off the network. It strips a port
// only when net.SplitHostPort parses one, so a bare IPv6 literal such as "::1" stays whole, and
// it leaves the loopback decision to netguard.IsLoopbackHost, the one owner of that check.
func isLoopbackBind(bind string) bool {
	host := strings.TrimSpace(bind)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return netguard.IsLoopbackHost(host)
}

// escapeLikePrefix escapes the LIKE metacharacters in a literal prefix.
//
// `_` is a single-character WILDCARD in SQL LIKE, and an MCP tool prefix is full of underscores --
// so an unescaped `mcp__server__` would match names it has no business matching. This is the same
// defect that corrupted the turn-efficiency read/act split (KOP-116 (#350)); it is escaped here rather than
// swapped to GLOB because the pattern is a caller-supplied server name and ESCAPE keeps the
// metacharacter handling explicit at the call site.
func escapeLikePrefix(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}
