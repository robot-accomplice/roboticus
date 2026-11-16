package mail

import (
	"strings"
	"testing"
)

const providerID = "mx.provider.example"

func msg(headers ...string) []byte {
	return []byte(strings.Join(headers, "\r\n") + "\r\nFrom: a@example.com\r\n\r\nbody\r\n")
}

func TestParseAuthenticationResults(t *testing.T) {
	genuine := "Authentication-Results: mx.provider.example; spf=pass smtp.mailfrom=example.com; dkim=pass header.d=example.com; dmarc=pass header.from=Example.com"
	forged := "Authentication-Results: mx.provider.example; dmarc=pass header.from=evil.example"

	tests := []struct {
		name  string
		raw   []byte
		id    string
		found bool
		want  AuthResults // compared field by field except Header
	}{
		{
			name: "genuine header", raw: msg(genuine), id: providerID, found: true,
			want: AuthResults{SPF: "pass", DKIM: "pass", DMARC: "pass", HeaderFromDomain: "example.com", DKIMDomain: "example.com"},
		},
		{
			name: "forged pass BELOW the genuine header is never used",
			raw:  msg("Authentication-Results: mx.provider.example; dmarc=fail header.from=example.com", forged),
			id:   providerID, found: true,
			want: AuthResults{DMARC: "fail", HeaderFromDomain: "example.com"},
		},
		{
			name: "forged pass ABOVE a header from another server does not win by position alone",
			raw:  msg("Authentication-Results: other.example; dmarc=pass header.from=evil.example", "Authentication-Results: mx.provider.example; dmarc=fail header.from=example.com"),
			id:   providerID, found: true,
			want: AuthResults{DMARC: "fail", HeaderFromDomain: "example.com"},
		},
		{name: "only a forged header from another authserv-id", raw: msg("Authentication-Results: attacker.example; dmarc=pass header.from=example.com"), id: providerID},
		{name: "no Authentication-Results header at all", raw: msg(), id: providerID},
		{name: "empty configured authserv-id", raw: msg(genuine), id: ""},
		{name: "blank configured authserv-id", raw: msg(genuine), id: "   "},
		{
			name: "authserv-id is case-insensitive and trimmed", raw: msg("authentication-RESULTS: MX.Provider.Example; dmarc=pass header.from=example.com"),
			id: "  mx.provider.example ", found: true,
			want: AuthResults{DMARC: "pass", HeaderFromDomain: "example.com"},
		},
		{name: "authserv-id must match exactly, not as a prefix", raw: msg("Authentication-Results: mx.provider.example.evil.test; dmarc=pass header.from=example.com"), id: providerID},
		{
			name: "folded header",
			raw:  msg("Authentication-Results: mx.provider.example 1;\r\n\tspf=pass\r\n\tsmtp.mailfrom=example.com;\r\n dmarc=pass\r\n header.from=example.com"),
			id:   providerID, found: true,
			want: AuthResults{SPF: "pass", DMARC: "pass", HeaderFromDomain: "example.com"},
		},
		{
			name: "comments containing ; and = and parentheses",
			raw:  msg("Authentication-Results: mx.provider.example (a; b=c (nested; d=e));\r\n dmarc=fail (policy=reject; dmarc=pass) header.from=example.com"),
			id:   providerID, found: true,
			want: AuthResults{DMARC: "fail", HeaderFromDomain: "example.com"},
		},
		{
			name: "quoted string with ; and = and spaces",
			raw:  msg(`Authentication-Results: mx.provider.example; dkim=fail reason="bad; dmarc=pass header.d=evil" header.d=example.com; dmarc=none header.from=example.com`),
			id:   providerID, found: true,
			want: AuthResults{DKIM: "fail", DKIMDomain: "example.com", DMARC: "none", HeaderFromDomain: "example.com"},
		},
		{
			name: "unquoted value containing =",
			raw:  msg("Authentication-Results: mx.provider.example; spf=pass smtp.mailfrom=bounce+a=b@example.com; dmarc=pass header.from=example.com"),
			id:   providerID, found: true,
			want: AuthResults{SPF: "pass", DMARC: "pass", HeaderFromDomain: "example.com"},
		},
		{
			name: "several dkim results prefer a pass",
			raw:  msg("Authentication-Results: mx.provider.example; dkim=fail header.d=a.example; dkim=pass header.d=example.com"),
			id:   providerID, found: true,
			want: AuthResults{DKIM: "pass", DKIMDomain: "example.com"},
		},
		{name: "none form", raw: msg("Authentication-Results: mx.provider.example 1; none"), id: providerID, found: true},
		{
			name: "malformed topmost match fails closed and does not fall back to a lower match",
			raw:  msg("Authentication-Results: mx.provider.example; dmarc header.from=example.com", genuine),
			id:   providerID,
		},
		{name: "unterminated comment fails closed", raw: msg("Authentication-Results: mx.provider.example; dmarc=pass (oops header.from=example.com"), id: providerID},
		{name: "unterminated quote fails closed", raw: msg(`Authentication-Results: mx.provider.example; dkim=pass reason="oops header.d=example.com`), id: providerID},
		{name: "header placed in the body is ignored", raw: []byte("From: a@example.com\r\n\r\n" + genuine + "\r\n"), id: providerID},
		{
			// An unreadable header may BE the provider's. Reading past it would reach a header
			// the sender wrote, so the scan stops instead of falling through to the forgery.
			name: "unreadable header above a forged match stops the scan",
			raw: msg("Authentication-Results: (unterminated comment",
				"Authentication-Results: mx.provider.example; dmarc=pass header.from=example.com"),
			id: providerID,
		},
		{
			// A clean header from another handler is a real mismatch, not a failure, so the
			// genuine header below it is still found.
			name: "readable header from another authserv-id does not stop the scan",
			raw:  msg("Authentication-Results: relay.other.example; dmarc=fail header.from=example.com", genuine),
			id:   providerID, found: true,
			want: AuthResults{SPF: "pass", DKIM: "pass", DMARC: "pass", HeaderFromDomain: "example.com", DKIMDomain: "example.com"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ParseAuthenticationResults(tt.raw, tt.id)
			if got.Found != tt.found {
				t.Fatalf("Found = %v, want %v (%+v)", got.Found, tt.found, got)
			}
			gotCmp, wantCmp := got, tt.want
			gotCmp.Header, gotCmp.Found, wantCmp.Found = "", false, false
			if gotCmp != wantCmp {
				t.Errorf("got %+v, want %+v", gotCmp, wantCmp)
			}
			if tt.found && !strings.HasPrefix(strings.ToLower(got.Header), "authentication-results:") {
				t.Errorf("Header = %q", got.Header)
			}
			if !tt.found && got != (AuthResults{}) {
				t.Errorf("a failure must return the zero value, got %+v", got)
			}
		})
	}
}

func TestParseAuthenticationResultsKeepsExactHeaderBytes(t *testing.T) {
	hdr := "Authentication-Results: mx.provider.example;\r\n\t dmarc=pass   (c)\r\n header.from=example.com"
	got := ParseAuthenticationResults(msg(hdr), providerID)
	if got.Header != hdr {
		t.Errorf("Header = %q, want %q", got.Header, hdr)
	}
}

func TestSplitHeaders(t *testing.T) {
	fields, body := SplitHeaders([]byte("A: 1\r\n  cont\r\nB: 2\r\n\r\nbody\r\n"))
	if len(fields) != 2 || string(fields[0].Raw) != "A: 1\r\n  cont\r\n" || fields[1].Name != "B" || string(body) != "body\r\n" {
		t.Errorf("fields = %q, body = %q", fields, body)
	}
}
