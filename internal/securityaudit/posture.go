// Package securityaudit is the SINGLE source of security-posture truth (#18).
//
// Before this, `roboticus security audit` ran one set of posture checks inline in
// cmd/admin while the mechanic security domain ran a separate, narrower set in
// internal/mechanic. They disagreed: the authoritative audit warned "Sandbox
// disabled, Rate limiting disabled" while `mechanic security` printed
// "healthy: no security posture issues detected". A repair plane that can't SEE an
// issue can't repair it, so the divergence was a real defect, not cosmetic.
//
// AuditPosture is now consumed by BOTH surfaces. Neither runs its own posture
// logic, so they can never drift apart again. The mechanic adds its repairable
// keystore/path-drift findings on top of these posture findings; it does not
// re-implement them.
package securityaudit

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"roboticus/internal/configstate"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/netguard"
)

// Level mirrors the audit row severity. Only Warn findings count as issues.
type Level string

const (
	LevelOK   Level = "ok"
	LevelWarn Level = "warn"
	LevelInfo Level = "info"
)

// Finding is one posture check result.
type Finding struct {
	Level  Level
	Check  string
	Detail string
}

// IsIssue reports whether a finding is a posture problem (a warning).
func (f Finding) IsIssue() bool { return f.Level == LevelWarn }

// CountIssues returns how many findings are warnings.
func CountIssues(findings []Finding) int {
	n := 0
	for _, f := range findings {
		if f.IsIssue() {
			n++
		}
	}
	return n
}

// AuditPosture runs the authoritative security-posture checks against the loaded
// config. configPath is the persisted config file used only for the file-permission
// check; pass "" to skip it (e.g. report-only callers without a path). ks is the
// keystore the provider keys resolve from; pass nil when it cannot be opened, and
// every non-local provider then reports its key as missing (fail loud, never a
// believed-present key). Both `roboticus security audit` and the mechanic share it.
func AuditPosture(cfg core.Config, configPath string, ks *keystore.Keystore) []Finding {
	var findings []Finding
	add := func(level Level, check, detail string) {
		findings = append(findings, Finding{Level: level, Check: check, Detail: detail})
	}

	// Provider API keys. A key ref names a secret; only the keystore says whether the
	// secret exists, so the check resolves each provider the same way the runtime does.
	hasAPIKey := false
	for _, p := range cfg.Providers {
		if p.APIKeyRef != "" {
			hasAPIKey = true
		}
	}
	add(providerKeyFinding(cfg.Providers, ks))

	// Bind address.
	bind := cfg.Server.Bind
	if bind == "" {
		bind = "localhost"
	}
	// All-interfaces is decided once: the bind finding and the exposure finding below both
	// read it. IsUnspecified covers "0.0.0.0", "::" and every other spelling of them.
	bindIP := net.ParseIP(bind)
	allInterfaces := bindIP != nil && bindIP.IsUnspecified()
	switch {
	case allInterfaces:
		add(LevelWarn, "Bind address", fmt.Sprintf("%s exposes service to all interfaces", bind))
	case netguard.IsLoopbackHost(bind):
		add(LevelOK, "Bind address", fmt.Sprintf("%s (loopback)", bind))
	default:
		add(LevelOK, "Bind address", bind)
	}

	// Config file permissions. POSIX mode bits only, so skip on Windows: Go
	// synthesizes 0666 (writable) / 0444 (read-only) for every file there because
	// access is governed by ACLs, not mode bits — a mode-based "broad permissions"
	// check would flag 0666 as a false positive on every Windows install.
	if configPath != "" && runtime.GOOS != "windows" {
		if info, err := os.Stat(configPath); err == nil {
			perm := info.Mode().Perm()
			if perm&0o077 != 0 {
				add(LevelWarn, "Config file permissions", fmt.Sprintf("%s has broad permissions: %o", configPath, perm))
			} else {
				add(LevelOK, "Config file permissions", fmt.Sprintf("%o", perm))
			}
		}
	}

	// Sandbox.
	if cfg.Sandbox.Enabled {
		add(LevelOK, "Sandbox", "enabled")
	} else {
		add(LevelWarn, "Sandbox", "disabled")
	}

	// Approvals.
	if cfg.Approvals.Enabled {
		add(LevelOK, "Approval workflow", "enabled")
	} else {
		add(LevelWarn, "Approval workflow", "disabled: gated tools run without an operator decision")
	}

	// Wallet file encryption.
	walletPath := cfg.Wallet.Path
	if walletPath == "" {
		walletPath = filepath.Join(core.ConfigDir(), "wallet.json")
	}
	if walletData, readErr := os.ReadFile(walletPath); readErr == nil {
		var parsed map[string]any
		if json.Unmarshal(walletData, &parsed) == nil {
			add(LevelWarn, "Wallet file", fmt.Sprintf("%s appears to be plaintext JSON (not encrypted)", walletPath))
		} else {
			add(LevelOK, "Wallet file", fmt.Sprintf("%s appears encrypted", walletPath))
		}
	} else if !os.IsNotExist(readErr) {
		add(LevelInfo, "Wallet file", fmt.Sprintf("could not read %s: %v", walletPath, readErr))
	}

	// Bind address + API key combination.
	if allInterfaces && !hasAPIKey {
		add(LevelWarn, "Network exposure", "service exposed on all interfaces without API key authentication")
	}

	// Rate limiting.
	if cfg.RateLimit.Enabled {
		add(LevelOK, "Rate limiting", fmt.Sprintf("enabled (%d req / %d sec window)", cfg.RateLimit.RequestsPerWindow, cfg.RateLimit.WindowSeconds))
	} else {
		add(LevelWarn, "Rate limiting", "disabled")
	}

	// Operator identity when external channels are enabled (KOP-393).
	if enabledChannels := EnabledMessagingChannels(cfg.Channels); len(enabledChannels) > 0 {
		if len(cfg.Security.OperatorSenderIDs) == 0 {
			add(LevelWarn, "Operator identity", fmt.Sprintf("channels enabled (%s) but security.operator_sender_ids is empty; operator messages will get Peer authority", strings.Join(enabledChannels, ", ")))
		} else {
			add(LevelOK, "Operator identity", fmt.Sprintf("%d operator id(s) configured for enabled channels (%s)", len(cfg.Security.OperatorSenderIDs), strings.Join(enabledChannels, ", ")))
		}
	}

	// Sandbox configuration detail.
	if cfg.Sandbox.Enabled {
		detail := ""
		if cfg.Sandbox.MaxMemoryBytes > 0 {
			detail += fmt.Sprintf("max_memory=%dMB", cfg.Sandbox.MaxMemoryBytes/(1024*1024))
		}
		if len(cfg.Sandbox.AllowedPaths) > 0 {
			if detail != "" {
				detail += ", "
			}
			detail += fmt.Sprintf("allowed_paths=%d", len(cfg.Sandbox.AllowedPaths))
		}
		if detail != "" {
			add(LevelOK, "Sandbox details", detail)
		}
	}

	// Inbound sender authentication (KOP-324).
	//
	// Report the implementation, not the flag. This block once reported LevelOK off
	// cfg.DKIM.Enabled alone while the verifier had no production caller, so an operator
	// who turned DKIM on was told a protection was active while every inbound message
	// went unverified. A posture report that asserts an unwired control turns an unknown
	// risk into a believed-safe one, which is worse than reporting nothing.
	//
	// The control now exists, and it takes TWO settings. The provider's own
	// Authentication-Results header is the primary check and is read only when
	// channels.email.authserv_id names the provider; local DKIM verification is the second
	// check and runs only when dkim.enabled is on. A sender passes only when both pass, so
	// either one alone authenticates nobody and inbound mail stays capped at Peer authority
	// (core.ChannelSenderIdentityIsUnauthenticated). Half-configured must therefore read as
	// an issue, not as OK.
	//
	// cfg.Channels.Email is nil when the email channel is off. There is then no inbound
	// mail to authenticate, so the id reads as unset and the report falls to the "off"
	// row rather than warning about a channel the operator does not run.
	authserv := ""
	if cfg.Channels.Email != nil {
		authserv = cfg.Channels.Email.AuthservID
	}
	switch {
	case cfg.DKIM.Enabled && authserv != "":
		add(LevelOK, "Inbound sender authentication", "active: provider Authentication-Results from "+authserv+", plus local DKIM verification")
	case cfg.DKIM.Enabled:
		add(LevelWarn, "Inbound sender authentication", "INCOMPLETE - local DKIM verification runs, but channels.email.authserv_id is unset, so the provider's Authentication-Results header is never read and NO sender is authenticated; inbound mail stays capped at Peer authority")
	case authserv != "":
		add(LevelWarn, "Inbound sender authentication", "INCOMPLETE - channels.email.authserv_id is set, but dkim.enabled is off, so no local signature is verified and NO sender is authenticated; inbound mail stays capped at Peer authority")
	default:
		add(LevelInfo, "Inbound sender authentication", "off - no sender is authenticated; inbound mail is capped at Peer authority. Restrict who may mail the agent with channels.email.allowed_senders")
	}

	return findings
}

// providerKeyFinding reports whether every configured provider can authenticate. A
// local provider needs no key. Any other provider whose key does not resolve in the
// keystore is named in the warning, so the operator knows which one to fix.
func providerKeyFinding(providers map[string]core.ProviderConfig, ks *keystore.Keystore) (Level, string, string) {
	const check = "Provider API keys"
	if len(providers) == 0 {
		return LevelWarn, check, "no providers configured"
	}
	var missing []string
	for name, p := range providers {
		if status, _ := configstate.ProviderKeyStatus(name, p, ks); status == "missing" {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return LevelOK, check, "present"
	}
	sort.Strings(missing)
	if ks == nil || !ks.IsUnlocked() {
		return LevelWarn, check, "keystore unavailable; cannot verify key for provider(s): " + strings.Join(missing, ", ")
	}
	return LevelWarn, check, "no stored key for provider(s): " + strings.Join(missing, ", ")
}

// EnabledMessagingChannels returns the sorted names of enabled inbound messaging channels.
func EnabledMessagingChannels(ch core.ChannelsConfig) []string {
	var names []string
	if ch.Discord != nil && ch.Discord.Enabled {
		names = append(names, "discord")
	}
	if ch.Email != nil && ch.Email.Enabled {
		names = append(names, "email")
	}
	if ch.Signal != nil && ch.Signal.Enabled {
		names = append(names, "signal")
	}
	if ch.Slack != nil && ch.Slack.Enabled {
		names = append(names, "slack")
	}
	if ch.Telegram != nil && ch.Telegram.Enabled {
		names = append(names, "telegram")
	}
	if ch.WhatsApp != nil && ch.WhatsApp.Enabled {
		names = append(names, "whatsapp")
	}
	return names
}
