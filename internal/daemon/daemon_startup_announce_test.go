package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
)

// Startup announcements must queue an "online" message to the authoritative operator on
// each channel that has a resolvable operator recipient, and silently skip channels that
// don't (e.g. discord, which has no operator-style test target).
func TestAnnounceStartup_QueuesForOperatorOnResolvableChannels(t *testing.T) {
	q := channel.NewDeliveryQueue(nil)
	r := channel.NewRouter(q)
	cfg := core.DefaultConfig()
	cfg.Agent.Name = "Duncan"
	cfg.Channels.StartupAnnouncements = []string{"telegram", "discord"}
	cfg.Security.OperatorSenderIDs = []string{"55501"}

	d := &Daemon{router: r, cfg: &cfg}
	d.announceStartup()

	items := q.DrainReady()
	if len(items) != 1 {
		t.Fatalf("want 1 queued announcement (telegram; discord has no operator recipient), got %d", len(items))
	}
	it := items[0]
	if it.Channel != "telegram" || it.RecipientID != "55501" {
		t.Fatalf("announcement target wrong: channel=%q recipient=%q", it.Channel, it.RecipientID)
	}
	if !strings.Contains(it.Content, "Duncan is online") {
		t.Fatalf("announcement content = %q, want it to say the agent is online", it.Content)
	}
}

// No configured channels => nothing queued (and no panic).
func TestAnnounceStartup_EmptyIsNoop(t *testing.T) {
	q := channel.NewDeliveryQueue(nil)
	r := channel.NewRouter(q)
	cfg := core.DefaultConfig()
	d := &Daemon{router: r, cfg: &cfg}
	d.announceStartup()
	if n := q.PendingCount(); n != 0 {
		t.Fatalf("no startup_announcements should queue nothing, got %d", n)
	}
}
