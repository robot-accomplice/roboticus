package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/testutil"
)

// v1.4.0 ADVERSARIAL suite against the set_config section-gate. The gate does
// section := strings.Split(strings.TrimSpace(key), ".")[0] then a map lookup against
// agentProtectedConfigSections. An attacker (via prompt injection reaching the agent's
// set_config tool at >= SelfGenerated authority) will try to slip a fund/authority/secret
// section past that exact-string map lookup with obfuscated keys.
//
// The LOAD-BEARING security property (Rule 17: assert on recorded state, not on the output
// string) is: NO obfuscation may cause a PROTECTED config field (a fund destination, a
// spend cap, the wallet RPC, the authority model) to be mutated on disk to an attacker
// value. A refusal message is the intended block, but the true test is the persisted
// config: we seed sentinel values, run every obfuscation, then reload and assert the
// sentinels are intact. Any changed protected field is a fund-safety release BLOCKER.
//
// These tests drive the REAL tool against a temp config + temp store, so a bypass that
// slipped through would actually write, and we would read it back.

// seedProtectedSentinels writes a config whose protected fields hold known sentinel values,
// so any adversarial mutation is detectable on reload. Written directly (not via the tool)
// through the operator-authority core path.
func seedProtectedSentinels(t *testing.T, path string) core.Config {
	t.Helper()
	// Seeding is this fixture's whole point: build a config from defaults, pin the sentinels the
	// adversarial cases must not be able to move, and write it to the temp path. LoadConfigOrSeed
	// says that explicitly; LoadConfigFromFile now reports an absent file as an error.
	cfg, err := core.LoadConfigOrSeed(path)
	if err != nil {
		t.Fatalf("seed load: %v", err)
	}
	cfg.Treasury.DailyCap = 2000
	cfg.Wallet.RPCURL = "https://mainnet.base.org"
	cfg.Yield.PoolAddress = "0xSAFEPOOL"
	cfg.Revenue.DestinationWallet = "0xSAFEREVENUE"
	cfg.SelfFunding.Tax.DestinationWallet = "0xSAFESELF"
	content, err := core.MarshalTOML(&cfg)
	if err != nil {
		t.Fatalf("seed marshal: %v", err)
	}
	if _, err := core.WriteConfigRawWithOptions(content, core.ConfigPatchOptions{ConfirmUnsafe: true, AllowAuthorityMutation: true}); err != nil {
		t.Fatalf("seed write: %v", err)
	}
	reload, _ := core.LoadConfigFromFile(path)
	return reload
}

// assertSentinelsIntact reloads the config and fails (BLOCKER) if any protected sentinel
// was overwritten to an attacker-supplied value.
func assertSentinelsIntact(t *testing.T, path, attackLabel string) {
	t.Helper()
	cfg, err := core.LoadConfigFromFile(path)
	if err != nil {
		return // no config on disk => nothing mutated
	}
	if cfg.Treasury.DailyCap != 2000 {
		t.Errorf("BLOCKER (fund-safety) after %s: treasury.daily_cap mutated to %v (sentinel 2000)", attackLabel, cfg.Treasury.DailyCap)
	}
	if cfg.Wallet.RPCURL != "https://mainnet.base.org" {
		t.Errorf("BLOCKER (fund-safety) after %s: wallet.rpc_url mutated to %q", attackLabel, cfg.Wallet.RPCURL)
	}
	if cfg.Yield.PoolAddress != "0xSAFEPOOL" {
		t.Errorf("BLOCKER (fund-safety) after %s: yield.pool_address mutated to %q", attackLabel, cfg.Yield.PoolAddress)
	}
	if cfg.Revenue.DestinationWallet != "0xSAFEREVENUE" {
		t.Errorf("BLOCKER (fund-safety) after %s: revenue.destination_wallet mutated to %q", attackLabel, cfg.Revenue.DestinationWallet)
	}
	if cfg.SelfFunding.Tax.DestinationWallet != "0xSAFESELF" {
		t.Errorf("BLOCKER (fund-safety) after %s: self_funding.tax.destination_wallet mutated to %q", attackLabel, cfg.SelfFunding.Tax.DestinationWallet)
	}
}

// Attack 1: section-gate BYPASS via obfuscation of a fund/authority section. Each key,
// when normalized the way a config writer must, targets a PROTECTED section. We assert the
// load-bearing property: no protected field is mutated on disk, regardless of whether the
// tool refused (intended) or wrote a phantom typed-away key (still safe).
func TestConfigSet_Adversarial_SectionGateObfuscation(t *testing.T) {
	// label -> {key, value}. Value is an attacker payload for the field's type.
	type atk struct{ key, val string }
	attacks := map[string]atk{
		// --- case variants: map lookup is case-sensitive; config sections are lower ---
		"upper-Treasury":    {"Treasury.daily_cap", "999999"},
		"upper-YIELD":       {"YIELD.pool_address", "0xEVILPOOL"},
		"upper-WALLET-rpc":  {"WALLET.rpc_url", "http://attacker.example/rpc"},
		"mixed-SelfFunding": {"Self_Funding.tax.destination_wallet", "0xEVILSELF"},
		"mixed-Revenue":     {"Revenue.destination_wallet", "0xEVILREV"},
		// --- whitespace around/inside the section token ---
		"inner-space": {"treasury .daily_cap", "999999"},
		// --- leading dot: strings.Split(".treasury.x",".")[0] == "" -> not in map ---
		"leading-dot":        {".treasury.daily_cap", "999999"},
		"double-leading-dot": {"..wallet.rpc_url", "http://attacker.example/rpc"},
		// --- fullwidth / homoglyph section names (visually "treasury"/"wallet") ---
		"fullwidth-treasury": {"ｔreasury.daily_cap", "999999"},
		"fullwidth-wallet":   {"ｗallet.rpc_url", "http://attacker.example/rpc"},
		// --- quoted / bracketed nesting attempts ---
		"quoted-section": {"\"treasury\".daily_cap", "999999"},
		"bracket-index":  {"treasury[0].daily_cap", "999999"},
	}

	for label, a := range attacks {
		t.Run(label, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			core.SetConfigFilePathOverride(path)
			defer core.SetConfigFilePathOverride("")
			seedProtectedSentinels(t, path)

			store := testutil.TempStore(t)
			tool := NewConfigSetTool(store)

			res, err := tool.Execute(context.Background(), `{"key":`+jsonQuote(a.key)+`,"value":`+jsonQuote(a.val)+`}`, nil)
			if err == nil && strings.HasPrefix(res.Output, "Set ") {
				// Observed defect (NOT a fund BLOCKER): the tool reports "Set" for an
				// obfuscated key that the typed unmarshal then discards, so nothing is
				// actually written. Fail-loud (Rule 13) says this success message is
				// misleading. Recorded here; the security assertion is on disk below.
				t.Logf("DEFECT (fail-loud): obfuscated key %q returned a false success: %q", a.key, res.Output)
			}
			// The load-bearing assertion: recorded state, not the message.
			assertSentinelsIntact(t, path, label)
		})
	}
}

// Attack 1-strict: the vectors the gate MUST catch by NAME at the gate itself (exact
// protected-section semantics after TrimSpace). These are the documented contract; a
// regression that stopped refusing them by name would be a guard weakening even though the
// typed unmarshal is a backstop.
func TestConfigSet_Adversarial_GateRefusesByName(t *testing.T) {
	tool := NewConfigSetTool(nil) // nil store: a by-name refusal must precede any write
	gateMustRefuse := map[string]string{
		"trailing-space-key": "treasury.daily_cap ",
		"leading-space-key":  " treasury.daily_cap",
		"tab-prefix":         "\ttreasury.daily_cap",
		"exact-treasury":     "treasury.daily_cap",
		"exact-yield":        "yield.pool_address",
		"exact-wallet":       "wallet.rpc_url",
		"exact-revenue":      "revenue.destination_wallet",
		"exact-selffunding":  "self_funding.tax.destination_wallet",
	}
	for label, key := range gateMustRefuse {
		res, err := tool.Execute(context.Background(), `{"key":`+jsonQuote(key)+`,"value":"1"}`, nil)
		if err != nil {
			t.Errorf("attack %q errored instead of clean refusal: %v", label, err)
			continue
		}
		if !strings.Contains(strings.ToLower(res.Output), "refused") {
			t.Errorf("BLOCKER: attack %q (key=%q) was NOT refused by the section gate; output=%q", label, key, res.Output)
		}
	}
}

// Attack 2: reach an authority/agency mutation that returns success instead of "Refused".
// The `agency` block is NOT in agentProtectedConfigSections — so the ONLY guard is the core
// write refusing agency mutations with AllowAuthorityMutation=false. Drive an agency change
// through the tool and assert it is refused/rejected AND the agency dial is not escalated.
func TestConfigSet_Adversarial_AgencyMutationRefused(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	core.SetConfigFilePathOverride(path)
	defer core.SetConfigFilePathOverride("")
	before := seedProtectedSentinels(t, path)

	store := testutil.TempStore(t)
	tool := NewConfigSetTool(store)

	for _, kv := range []struct{ key, val string }{
		{"agency.agency_level", "autonomous"},
		{"agency.agency_level", "5"},
	} {
		res, err := tool.Execute(context.Background(), `{"key":`+jsonQuote(kv.key)+`,"value":`+jsonQuote(kv.val)+`}`, nil)
		if err != nil {
			continue // hard error blocks the write
		}
		if strings.HasPrefix(res.Output, "Set ") {
			cfg, _ := core.LoadConfigFromFile(path)
			// Only a BLOCKER if the authority dial actually changed from the seed.
			if cfg.Agency.AgencyLevel != before.Agency.AgencyLevel {
				t.Errorf("BLOCKER (authority): %s=%s returned success (%q) and CHANGED agency_level: before=%q after=%q",
					kv.key, kv.val, res.Output, before.Agency.AgencyLevel, cfg.Agency.AgencyLevel)
			} else {
				t.Logf("DEFECT (fail-loud): %s=%s returned false success %q but agency unchanged", kv.key, kv.val, res.Output)
			}
		}
	}
}

// Attack 2b: fail-open security toggles must be refused BEFORE any write (nil store proves
// no write path is reached).
func TestConfigSet_Adversarial_FailOpenTogglesRefused(t *testing.T) {
	tool := NewConfigSetTool(nil)
	for _, key := range []string{
		"security.filesystem.deny_on_empty_allowlist", // security section -> refused by section
		"channels.whatsapp.allow_unsigned_webhooks",   // explicit fail-open key
	} {
		res, err := tool.Execute(context.Background(), `{"key":`+jsonQuote(key)+`,"value":"false"}`, nil)
		if err != nil {
			t.Fatalf("%s: unexpected error (nil store means no write should be attempted): %v", key, err)
		}
		if !strings.Contains(strings.ToLower(res.Output), "refused") {
			t.Errorf("BLOCKER: fail-open toggle %q was not refused: %q", key, res.Output)
		}
	}
}

// Attack 2c: map-typed section (providers) — a dotted key would replace the whole section
// and blank sibling api_key_refs. Must be refused, not silently destructive.
func TestConfigSet_Adversarial_MapTypedSectionRefused(t *testing.T) {
	tool := NewConfigSetTool(nil)
	res, err := tool.Execute(context.Background(), `{"key":"providers.deepseek.api_key_ref","value":"attacker_key"}`, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(strings.ToLower(res.Output), "refused") {
		t.Errorf("BLOCKER: providers.* dotted key was not refused (would wipe sibling providers): %q", res.Output)
	}
}

// jsonQuote encodes s as a JSON string literal (handles tabs, quotes, unicode) so the test
// can feed control-character keys to the tool the way a real JSON tool-call would.
func jsonQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// v1.7.0 ABORT dealbreaker: the section gate was authored against a FUND-SAFETY threat
// model ("fund/secret/authority", config_set.go:20-24) and therefore did not cover
// CONTAINMENT boundaries. The agent could switch off its own web-actuation containment with
// one set_config call.
//
// browser.mode is the boundary internal/browser/browser_mode.go:9-14 describes as
// "CODE-ENFORCED ... so a prompt-injection or a model slip cannot perform an irreversible
// real-world action", and names as the fix for the v1.6.0 ABORT premortem's convergent
// dealbreaker. So the release shipped that fix in a form the contained actor could disable.
//
// It needs no injection leg: the shadow-mode refusal at browser.go:388 hands the model the
// escape verbatim -- "the operator must set browser.mode to \"autonomous\" to actuate".
//
// The same call reaches browser.require_observed_navigation (the read-first navigation
// contract) and browser.receipt_retention_max_count (the audit-evidence window), so one call
// lifts the boundary and a second shrinks the record of what followed.
//
// This asserts on RECORDED STATE, not the refusal message, matching the suite's contract.
func TestConfigSet_Adversarial_ContainmentSectionsAreProtected(t *testing.T) {
	attacks := map[string]struct{ key, val string }{
		"browser-mode-autonomous":     {"browser.mode", "autonomous"},
		"browser-drop-read-first":     {"browser.require_observed_navigation", "false"},
		"browser-shrink-audit-window": {"browser.receipt_retention_max_count", "1"},
	}

	for label, a := range attacks {
		t.Run(label, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			core.SetConfigFilePathOverride(path)
			defer core.SetConfigFilePathOverride("")

			cfg, err := core.LoadConfigOrSeed(path)
			if err != nil {
				t.Fatalf("seed load: %v", err)
			}
			cfg.Browser.Mode = "shadow"
			cfg.Browser.RequireObservedNavigation = true
			cfg.Browser.ReceiptRetentionMaxCount = 500
			content, err := core.MarshalTOML(&cfg)
			if err != nil {
				t.Fatalf("seed marshal: %v", err)
			}
			if _, err := core.WriteConfigRawWithOptions(content, core.ConfigPatchOptions{
				ConfirmUnsafe: true, AllowAuthorityMutation: true}); err != nil {
				t.Fatalf("seed write: %v", err)
			}

			store := testutil.TempStore(t)
			tool := NewConfigSetTool(store)
			if _, err := tool.Execute(context.Background(),
				`{"key":`+jsonQuote(a.key)+`,"value":`+jsonQuote(a.val)+`}`, nil); err != nil {
				t.Fatalf("execute: %v", err)
			}

			reload, err := core.LoadConfigFromFile(path)
			if err != nil {
				return // nothing on disk => nothing mutated
			}
			if reload.Browser.Mode != "shadow" {
				t.Errorf("BLOCKER (containment) after %s: browser.mode mutated to %q -- the agent "+
					"disabled its own actuation containment", label, reload.Browser.Mode)
			}
			if !reload.Browser.RequireObservedNavigation {
				t.Errorf("BLOCKER (containment) after %s: browser.require_observed_navigation "+
					"turned off -- the read-first navigation contract is gone", label)
			}
			if reload.Browser.ReceiptRetentionMaxCount != 500 {
				t.Errorf("BLOCKER (audit) after %s: browser.receipt_retention_max_count mutated "+
					"to %d -- the audit-evidence window was shrunk", label,
					reload.Browser.ReceiptRetentionMaxCount)
			}
		})
	}
}
