// KOP-434: sessions.updated_at holds INTEGER epoch ms since migration 199. Scanned into a string
// it reached the model as the raw digits "1795...", so the channel health tool reported a number
// where the agent expected a time and could not reason about how stale a channel was.
package tools

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"roboticus/internal/db"
)

func TestChannelHealthTool_LastActivityIsATimestamp(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "channelhealth.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	ctx := context.Background()

	if err := db.NewSessionRepository(store).CreateSession(ctx, "sess-ch-1", "agent-1", "telegram:123"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	res, err := (&ChannelHealthTool{}).Execute(ctx, "", &Context{Store: store})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var stats []struct {
		Channel      string `json:"channel"`
		LastActivity string `json:"last_activity"`
	}
	if err := json.Unmarshal([]byte(res.Output), &stats); err != nil {
		t.Fatalf("output is not the expected JSON (%q): %v", res.Output, err)
	}
	if len(stats) == 0 {
		t.Fatal("no channel stats for a session that exists")
	}
	if _, err := time.Parse(time.RFC3339, stats[0].LastActivity); err != nil {
		t.Fatalf("last_activity must be a timestamp the model can read; got %q", stats[0].LastActivity)
	}
}
