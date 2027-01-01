package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

func TestConfigGetTool_ReadsLiveSnapshotAndRedactsSecrets(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.APIKey = "super-secret-api-key-123"
	cfg.Agency.Outreach.MaxPerDay = 42
	holder := core.NewConfigHolder(&cfg)

	tool := NewConfigGetTool(&cfg, holder)

	// Dotted key lookup reflects live ConfigHolder snapshot.
	res, err := tool.Execute(context.Background(), `{"key":"agency.outreach.max_per_day"}`, nil)
	if err != nil || !strings.Contains(res.Output, "42") {
		t.Fatalf("get_config key lookup failed: res=%+v err=%v", res, err)
	}

	// Secret fields must always be redacted.
	res, err = tool.Execute(context.Background(), `{"section":"server"}`, nil)
	if err != nil {
		t.Fatalf("get_config server section failed: %v", err)
	}
	if strings.Contains(res.Output, "super-secret-api-key-123") {
		t.Fatalf("get_config leaked server.api_key in output: %s", res.Output)
	}
	if !strings.Contains(res.Output, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] marker for server.api_key, got: %s", res.Output)
	}
}

func TestConfigSetTool_OperatorConfirmedProtectedChangeAndTaintRefusal(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	cfgPath := filepath.Join(home, ".roboticus", "roboticus.toml")
	cfg := seedProtectedSentinels(t, cfgPath)
	holder := core.NewConfigHolder(&cfg)
	store := testutil.TempStore(t)

	appliedAgency := false
	tool := NewConfigSetTool(store)
	tool.SetConfigHolder(holder)
	tool.SetAgencyApply(func(_ context.Context, a core.AgencyConfig) error {
		appliedAgency = a.Outreach.MaxPerDay == 50
		return nil
	})

	// 1. Tainted turn (even with Operator authority + ConsentConfirmed) MUST be hard-blocked.
	res, err := tool.Execute(context.Background(), `{"key":"agency.outreach.max_per_day","value":"50"}`, &Context{
		Authority:        core.AuthorityOperator,
		UntrustedSource:  "read_mail",
		ConsentConfirmed: true,
	})
	if err != nil || !strings.Contains(res.Output, "Refused") {
		t.Fatalf("tainted turn must be refused, got res=%+v err=%v", res, err)
	}
	if loaded, _ := core.LoadConfigFromFile(cfgPath); loaded.Agency.Outreach.MaxPerDay == 50 {
		t.Fatal("tainted turn mutated protected agency config on disk")
	}

	// 2. Unconfirmed operator (ConsentConfirmed=false) MUST be blocked on protected sections.
	res, err = tool.Execute(context.Background(), `{"key":"browser.mode","value":"autonomous"}`, &Context{
		Authority:        core.AuthorityOperator,
		ConsentConfirmed: false,
	})
	if err != nil || !strings.Contains(res.Output, "Refused") {
		t.Fatalf("unconfirmed operator must be refused on protected section, got res=%+v err=%v", res, err)
	}

	// 3. Non-operator (even with ConsentConfirmed=true) MUST be blocked on protected sections.
	res, err = tool.Execute(context.Background(), `{"key":"browser.mode","value":"autonomous"}`, &Context{
		Authority:        core.AuthorityPeer,
		ConsentConfirmed: true,
	})
	if err != nil || !strings.Contains(res.Output, "Refused") {
		t.Fatalf("non-operator must be refused on protected section, got res=%+v err=%v", res, err)
	}

	// 4. Verified operator + untainted + ConsentConfirmed=true succeeds on agency.* and applies live.
	res, err = tool.Execute(context.Background(), `{"key":"agency.outreach.max_per_day","value":"50"}`, &Context{
		Authority:        core.AuthorityOperator,
		ConsentConfirmed: true,
	})
	if err != nil || !strings.Contains(res.Output, "applied live") {
		t.Fatalf("confirmed operator agency change failed: res=%+v err=%v", res, err)
	}
	if !appliedAgency {
		t.Fatal("expected agencyApply hook to run with MaxPerDay=50")
	}
	if cur := holder.Current(); cur == nil || cur.Agency.Outreach.MaxPerDay != 50 {
		t.Fatalf("ConfigHolder not updated after set_config: %+v", cur)
	}
}

func TestConfigSetTool_OperatorConfirmedMapSectionMergesSafely(t *testing.T) {
	home := t.TempDir()
	testutil.SetHome(t, home)
	cfgPath := filepath.Join(t.TempDir(), "roboticus.toml")
	core.SetConfigFilePathOverride(cfgPath)
	defer core.SetConfigFilePathOverride("")

	cfg := core.DefaultConfig()
	cfg.Providers = map[string]core.ProviderConfig{
		"deepseek": {URL: "https://api.deepseek.com/v1", Format: "openai", Tier: "standard"},
		"openai":   {URL: "https://api.openai.com/v1", Format: "openai", Tier: "premium"},
	}
	raw, err := core.MarshalTOML(&cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}

	tool := NewConfigSetTool(testutil.TempStore(t))

	// 1. Tainted operator call on providers.* is refused.
	res, err := tool.Execute(context.Background(), `{"key":"providers.deepseek.tier","value":"fast"}`, &Context{
		Authority:        core.AuthorityOperator,
		UntrustedSource:  "read_inbox",
		ConsentConfirmed: true,
	})
	if err != nil || !strings.Contains(res.Output, "Refused") {
		t.Fatalf("tainted providers.* change must be refused, got res=%+v err=%v", res, err)
	}

	// 2. Incomplete dotted path (providers.deepseek) is refused even when operator-confirmed.
	res, err = tool.Execute(context.Background(), `{"key":"providers.deepseek","value":"fast"}`, &Context{
		Authority:        core.AuthorityOperator,
		ConsentConfirmed: true,
	})
	if err != nil || !strings.Contains(res.Output, "Refused") {
		t.Fatalf("incomplete providers path must be refused, got res=%+v err=%v", res, err)
	}

	// 3. Operator-confirmed providers.deepseek.tier merges without wiping sibling provider or sibling fields.
	res, err = tool.Execute(context.Background(), `{"key":"providers.deepseek.tier","value":"fast"}`, &Context{
		Authority:        core.AuthorityOperator,
		ConsentConfirmed: true,
	})
	if err != nil || !strings.Contains(res.Output, "Set providers.deepseek.tier = fast") {
		t.Fatalf("operator-confirmed provider update failed: res=%+v err=%v", res, err)
	}
	loaded, err := core.LoadConfigFromFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	ds, ok := loaded.Providers["deepseek"]
	if !ok || ds.Tier != "fast" || ds.URL != "https://api.deepseek.com/v1" || ds.Format != "openai" {
		t.Fatalf("deepseek provider not merged cleanly: %+v", ds)
	}
	oa, ok := loaded.Providers["openai"]
	if !ok || oa.URL != "https://api.openai.com/v1" || oa.Tier != "premium" {
		t.Fatalf("sibling openai provider was clobbered: %+v", oa)
	}
}
