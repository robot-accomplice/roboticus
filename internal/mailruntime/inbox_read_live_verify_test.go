package mailruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/mail"
)

// TestLiveInboxRead is a MANUAL, gated verification against the real configured
// mailbox (e.g. a Proton Bridge). It is skipped unless ROBOTICUS_LIVE_IMAP_VERIFY=1.
// Read-only: ListRecent fetches with BODY.PEEK and never touches state.db.
func TestLiveInboxRead(t *testing.T) {
	if os.Getenv("ROBOTICUS_LIVE_IMAP_VERIFY") != "1" {
		t.Skip("set ROBOTICUS_LIVE_IMAP_VERIFY=1 to run against the live bridge")
	}
	cfgPath := os.Getenv("ROBOTICUS_CONFIG")
	if cfgPath == "" {
		home, _ := os.UserHomeDir()
		cfgPath = filepath.Join(home, ".roboticus", "roboticus.toml")
	}
	cfg, err := core.LoadConfigFromFile(cfgPath)
	if err != nil {
		t.Fatalf("load config %s: %v", cfgPath, err)
	}
	if cfg.Channels.Email == nil || !cfg.Channels.Email.Enabled {
		t.Fatalf("email channel not enabled in %s", cfgPath)
	}
	ks, err := core.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}
	mcfg, err := ConfigFromCore(cfg.Channels.Email, cfg.Security.Filesystem.DenyOnEmptyAllowlist, ks)
	if err != nil {
		t.Fatalf("ConfigFromCore: %v", err)
	}
	t.Logf("connecting IMAP %s:%d (%s) user=%s", mcfg.IMAPHost, mcfg.IMAPPort, mcfg.IMAPSecurity, mcfg.Username)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	msgs, err := mail.NewService(mcfg).ListRecent(ctx, 10, 5)
	if err != nil {
		t.Fatalf("ListRecent: %v", err)
	}
	t.Logf("ListRecent returned %d message(s) from the last 10 days:", len(msgs))
	for i, m := range msgs {
		t.Logf("  [%d] from=%q date=%q subject=%q body_len=%d", i+1, m.From, m.Date, m.Subject, len(m.Body))
	}
}
