// Package securityaudit is the SINGLE source of security-posture truth (#18).
//
// Before this, `kopos security audit` ran one set of posture checks inline in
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

	"kopos/internal/core"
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
// check; pass "" to skip it (e.g. report-only callers without a path). The checks
// and their severities are exactly those `kopos security audit` historically
// produced — moved here verbatim so both that command and the mechanic share them.
func AuditPosture(cfg core.Config, configPath string) []Finding {
	var findings []Finding
	add := func(level Level, check, detail string) {
		findings = append(findings, Finding{Level: level, Check: check, Detail: detail})
	}

	// Provider API keys (via keystore refs).
	hasAPIKey := false
	for _, p := range cfg.Providers {
		if p.APIKeyRef != "" {
			hasAPIKey = true
		}
	}
	if !hasAPIKey {
		add(LevelWarn, "Provider API keys", "No provider API keys found in environment")
	} else {
		add(LevelOK, "Provider API keys", "present")
	}

	// Bind address.
	bind := cfg.Server.Bind
	if bind == "" {
		bind = "localhost"
	}
	ip := net.ParseIP(bind)
	switch {
	case ip != nil && !ip.IsLoopback() && bind != "0.0.0.0":
		add(LevelOK, "Bind address", bind)
	case bind == "0.0.0.0" || bind == "::":
		add(LevelWarn, "Bind address", fmt.Sprintf("%s exposes service to all interfaces", bind))
	default:
		add(LevelOK, "Bind address", fmt.Sprintf("%s (loopback)", bind))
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
		add(LevelInfo, "Approval workflow", "disabled")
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
	if (bind == "0.0.0.0" || bind == "::") && !hasAPIKey {
		add(LevelWarn, "Network exposure", "service exposed on all interfaces without API key authentication")
	}

	// Rate limiting.
	if cfg.RateLimit.Enabled {
		add(LevelOK, "Rate limiting", fmt.Sprintf("enabled (%d req / %d sec window)", cfg.RateLimit.RequestsPerWindow, cfg.RateLimit.WindowSeconds))
	} else {
		add(LevelWarn, "Rate limiting", "disabled")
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

	// DKIM configuration.
	//
	// The verifier in internal/channel/dkim.go has NO production caller: it is dead
	// code, and dkim.go's own comment concedes its canonicalization is "simplified"
	// and would be wrong even if wired. This block previously reported LevelOK
	// "enabled" off the config flag alone, so an operator who turned DKIM on was told
	// a protection was active while every inbound message went unverified.
	//
	// Report the implementation, not the flag. A posture report that asserts an
	// unwired control turns an unknown risk into a believed-safe one, which is worse
	// than reporting nothing. Inbound mail is capped below owner authority by
	// core.ChannelSenderIdentityIsUnauthenticated precisely because this is missing.
	if cfg.DKIM.Enabled {
		add(LevelWarn, "DKIM verification", "configured but NOT IMPLEMENTED - no signature is verified; inbound mail is capped below operator authority")
	} else {
		add(LevelInfo, "DKIM verification", "not implemented")
	}

	return findings
}
