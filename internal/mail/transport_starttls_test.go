package mail

import "testing"

// STARTTLS connects on a plain socket and upgrades in-protocol, so the implicit-
// TLS dialer must NOT wrap it in TLS at connect time.
func TestImplicitTLS_StartTLSConnectsPlain(t *testing.T) {
	useTLS, err := implicitTLSEnabledForEndpoint("127.0.0.1", 1143, SecurityStartTLS)
	if err != nil {
		t.Fatalf("implicitTLSEnabledForEndpoint: %v", err)
	}
	if useTLS {
		t.Fatal("STARTTLS must connect on a plain socket (upgrade happens in-protocol)")
	}
}

func TestWantsStartTLS(t *testing.T) {
	if !wantsStartTLS(SecurityStartTLS) {
		t.Error("wantsStartTLS(starttls) = false, want true")
	}
	for _, s := range []string{SecurityAuto, SecurityTLS, SecurityPlain, ""} {
		if wantsStartTLS(s) {
			t.Errorf("wantsStartTLS(%q) = true, want false", s)
		}
	}
}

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
