package tools

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/testutil"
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
	cfgPath := filepath.Join(home, ".kopos", "kopos.toml")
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
