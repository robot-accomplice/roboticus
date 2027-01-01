package db

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/core"
)

// The stored header must be the exact bytes the verdict rested on, so a later RCA can re-derive it.
func TestRecordSenderAuthStoresExactHeaderBytes(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	const header = "Authentication-Results: mx.corp.example;\r\n\tdmarc=pass header.from=example.com\r\n"
	err = NewInboundSenderAuthRepository(store).RecordSenderAuth(context.Background(), "email", "a@example.com", "m1",
		&core.SenderAuthResult{Authenticated: true, Reason: "ok", AuthservID: "mx.corp.example", DMARC: "pass", Aligned: true, Header: header, LocalDKIM: `[{"status":"pass"}]`})
	if err != nil {
		t.Fatalf("RecordSenderAuth: %v", err)
	}

	var gotHeader string
	var authenticated, aligned int
	if err := store.QueryRowContext(context.Background(),
		`SELECT header, authenticated, aligned FROM inbound_sender_auth WHERE platform=? AND chat_id=? AND message_id=?`,
		"email", "a@example.com", "m1").Scan(&gotHeader, &authenticated, &aligned); err != nil {
		t.Fatalf("select: %v", err)
	}
	if gotHeader != header {
		t.Fatalf("stored header = %q, want exact %q", gotHeader, header)
	}
	if authenticated != 1 || aligned != 1 {
		t.Fatalf("authenticated=%d aligned=%d, want 1 1", authenticated, aligned)
	}
}
