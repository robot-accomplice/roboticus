package mail

import (
	"context"
	"strings"
	"testing"
)

// A loopback bridge (Proton Bridge on 127.0.0.1) presents a self-signed cert and
// cannot be MITM'd over the network, so its TLS is verified with skip-verify;
// remote hosts must always be verified.
func TestMailTLSConfig_SkipsVerifyOnlyForLoopback(t *testing.T) {
	local := mailTLSConfig("127.0.0.1")
	if local.ServerName != "127.0.0.1" {
		t.Errorf("ServerName = %q, want 127.0.0.1", local.ServerName)
	}
	if !local.InsecureSkipVerify {
		t.Error("loopback bridge cert (self-signed) must use InsecureSkipVerify")
	}
	remote := mailTLSConfig("imap.example.com")
	if remote.InsecureSkipVerify {
		t.Error("remote host must be certificate-verified (InsecureSkipVerify must be false)")
	}
}

// POP3 has no STARTTLS upgrade here. Before the single resolver, a starttls
// POP3 account connected plain and never upgraded, so USER/PASS crossed the
// wire in clear text. The dial must refuse before it opens a socket.
func TestPOP3Dial_RefusesStartTLS(t *testing.T) {
	_, err := pop3Dial(context.Background(), "pop.example.com", DefaultPOP3Port, SecurityStartTLS)
	if err == nil || !strings.Contains(err.Error(), "STARTTLS is not supported") {
		t.Fatalf("pop3Dial with starttls: err = %v, want a STARTTLS refusal", err)
	}
}
