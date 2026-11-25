package mail

import (
	"net/smtp"
	"strings"
	"testing"
)

// A bearer token is a full credential for the mailbox. Over a connection without TLS
// anyone on the path could read and reuse it, so XOAUTH2 must refuse that, except to
// localhost.
func TestXOAuth2AuthRefusesAConnectionWithoutTLS(t *testing.T) {
	a := &xoauth2Auth{username: "bot@example.com", token: "tok", host: "smtp.gmail.com"}
	if _, _, err := a.Start(&smtp.ServerInfo{Name: "smtp.gmail.com", TLS: false}); err == nil {
		t.Fatal("XOAUTH2 sent a token over a connection without TLS")
	}
	mech, resp, err := a.Start(&smtp.ServerInfo{Name: "smtp.gmail.com", TLS: true})
	if err != nil || mech != "XOAUTH2" || !strings.Contains(string(resp), "auth=Bearer tok") {
		t.Fatalf("Start over TLS = %q, %q, %v; want XOAUTH2 with the bearer token", mech, resp, err)
	}
	local := &xoauth2Auth{username: "u", token: "tok", host: "127.0.0.1"}
	if _, _, err := local.Start(&smtp.ServerInfo{Name: "127.0.0.1"}); err != nil {
		t.Fatalf("localhost without TLS refused: %v", err)
	}
}
