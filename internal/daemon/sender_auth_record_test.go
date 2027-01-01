package daemon

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/db"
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

// A refused forged sender must leave a row that explains the refusal on its own: the provider
// words, the local DKIM result, the alignment and the reason. The raw message is gone by then,
// so a missing column here is evidence lost for root cause.
func TestRecordSenderAuthKeepsEveryVerdictFieldForForgedSender(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = store.Close() }()
	d := &Daemon{store: store}

	want := core.SenderAuthResult{
		Authenticated:    false,
		Reason:           "provider DMARC result is not pass",
		FromDomain:       "example.com",
		AuthservID:       "mx.corp.example",
		SPF:              "fail",
		DKIM:             "none",
		DMARC:            "fail",
		HeaderFromDomain: "example.com",
		Aligned:          true,
		Header:           "Authentication-Results: mx.corp.example; spf=fail; dkim=none; dmarc=fail header.from=example.com",
		LocalDKIM:        `[{"has_signature":true,"status":"fail","domain":"example.com"}]`,
	}
	d.recordSenderAuth(context.Background(), channel.InboundMessage{
		ID: "forged-1", Platform: "email", ChatID: "ceo@example.com", SenderAuth: &want,
	})

	var got core.SenderAuthResult
	var aligned, authenticated int
	err = store.QueryRowContext(context.Background(), `SELECT authserv_id, spf, dkim, dmarc, header_from_domain,
		from_domain, aligned, authenticated, reason, local_dkim, header
		FROM inbound_sender_auth WHERE platform='email' AND chat_id='ceo@example.com' AND message_id='forged-1'`).
		Scan(&got.AuthservID, &got.SPF, &got.DKIM, &got.DMARC, &got.HeaderFromDomain,
			&got.FromDomain, &aligned, &authenticated, &got.Reason, &got.LocalDKIM, &got.Header)
	if err != nil {
		t.Fatalf("forged sender left no row: %v", err)
	}
	got.Aligned, got.Authenticated = aligned == 1, authenticated == 1
	if got != want {
		t.Fatalf("recorded row = %+v\nwant          %+v", got, want)
	}
}
