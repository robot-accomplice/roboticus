package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"kopos/internal/channel"
	"kopos/internal/core"
	"kopos/internal/db"
)

// Each inbound message with a verdict produces one stored row holding the exact header bytes.
func TestRecordSenderAuthStoresRowPerInboundMessage(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	d := &Daemon{store: store}

	const header = "Authentication-Results: mx.corp.example; dmarc=fail header.from=example.com\r\n"
	d.recordSenderAuth(context.Background(), channel.InboundMessage{
		ID: "m1", Platform: "email", ChatID: "a@example.com",
		SenderAuth: &core.SenderAuthResult{Header: header, AuthservID: "mx.corp.example", DMARC: "fail"},
	})
	d.recordSenderAuth(context.Background(), channel.InboundMessage{ID: "m2", Platform: "email", ChatID: "a@example.com"})

	var n int
	var got string
	if err := store.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM inbound_sender_auth`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows = %d (err %v), want 1: only the message with a verdict is recorded", n, err)
	}
	if err := store.QueryRowContext(context.Background(), `SELECT header FROM inbound_sender_auth WHERE message_id='m1'`).Scan(&got); err != nil || got != header {
		t.Fatalf("header = %q (err %v), want exact %q", got, err, header)
	}
}
