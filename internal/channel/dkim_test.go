package channel

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"roboticus/internal/mail"
)

var testNow = time.Unix(1_800_000_000, 0)

// fakeResolver serves key records from a map so no test reaches the network.
type fakeResolver struct {
	records map[string][]string
	err     error
	calls   int
}

func (r *fakeResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	r.calls++
	if r.err != nil {
		return nil, r.err
	}
	txt, ok := r.records[name]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
	}
	return txt, nil
}

var (
	rsaKeyOnce sync.Once
	rsaKey     *rsa.PrivateKey
)

func testRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	rsaKeyOnce.Do(func() {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			panic(err)
		}
		rsaKey = k
	})
	return rsaKey
}

func rsaKeyRecord(t *testing.T, k *rsa.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKIXPublicKey(&k.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return "v=DKIM1; k=rsa; p=" + base64.StdEncoding.EncodeToString(der)
}

type signOpts struct {
	canon string // "relaxed/relaxed", "simple/simple", ...
	alg   string
	extra string // extra tags, e.g. "x=1; l=5"
	// ed, when set, signs with ed25519 instead of RSA.
	ed ed25519.PrivateKey
}

const testHeaders = "From: Alice <alice@example.com>\r\nTo: bob@corp.example\r\nSubject: Quarterly   numbers\r\n"
const testBody = "Hello Bob.\r\nThe numbers are attached. \r\n\r\n"

// signMessage builds a signed message. The signature header is placed on top, as a signer does.
func signMessage(t *testing.T, k *rsa.PrivateKey, o signOpts) []byte {
	t.Helper()
	if o.canon == "" {
		o.canon = "relaxed/relaxed"
	}
	if o.alg == "" {
		o.alg = "rsa-sha256"
	}
	bodyMode := "simple"
	if strings.HasSuffix(o.canon, "relaxed") {
		bodyMode = "relaxed"
	}
	bh := sha256.Sum256(canonicalBody([]byte(testBody), bodyMode))
	extra := ""
	if o.extra != "" {
		extra = "; " + o.extra
	}
	sigHeader := fmt.Sprintf("DKIM-Signature: v=1; a=%s; c=%s; d=example.com; s=sel;\r\n\th=from:to:subject; bh=%s%s;\r\n\tb=AAAA\r\n",
		o.alg, o.canon, base64.StdEncoding.EncodeToString(bh[:]), extra)
	msg := []byte(sigHeader + testHeaders + "\r\n" + testBody)

	fields, _ := mail.SplitHeaders(msg)
	sig, err := parseDKIMSignature(fields[0].Raw)
	if err != nil {
		t.Fatalf("test signer: %v", err)
	}
	digest := sha256.Sum256(headerHashInput(fields, 0, sig))
	var raw []byte
	if o.ed != nil {
		raw = ed25519.Sign(o.ed, digest[:])
	} else if raw, err = rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, digest[:]); err != nil {
		t.Fatal(err)
	}
	return []byte(strings.Replace(string(msg), "b=AAAA", "b="+base64.StdEncoding.EncodeToString(raw), 1))
}

func newTestVerifier(r TXTResolver) *DKIMVerifier {
	v := NewDKIMVerifier(true)
	v.Resolver = r
	v.Now = func() time.Time { return testNow }
	return v
}

func goodResolver(t *testing.T) *fakeResolver {
	return &fakeResolver{records: map[string][]string{"sel._domainkey.example.com": {rsaKeyRecord(t, testRSAKey(t))}}}
}

func TestCanonicalizationMatchesRFC6376Examples(t *testing.T) {
	// RFC 6376 section 3.4.5 vectors. They are fixed here so the signing helper in this file,
	// which reuses the production canonicalization, cannot hide a shared bug.
	body := []byte(" C \r\nD \t E\r\n\r\n\r\n")
	if got := string(canonicalBody(body, "relaxed")); got != " C\r\nD E\r\n" {
		t.Errorf("relaxed body = %q", got)
	}
	if got := string(canonicalBody(body, "simple")); got != " C \r\nD \t E\r\n" {
		t.Errorf("simple body = %q", got)
	}
	if got := string(canonicalBody(nil, "simple")); got != "\r\n" {
		t.Errorf("simple empty body = %q, want CRLF", got)
	}
	if got := string(canonicalBody(nil, "relaxed")); got != "" {
		t.Errorf("relaxed empty body = %q, want empty", got)
	}
	if got := string(canonicalHeader([]byte("B : Y\t\r\n\tZ  \r\n"), "relaxed")); got != "b:Y Z\r\n" {
		t.Errorf("relaxed header = %q", got)
	}
	if got := string(canonicalHeader([]byte("B : Y\t\r\n\tZ  \r\n"), "simple")); got != "B : Y\t\r\n\tZ  \r\n" {
		t.Errorf("simple header = %q", got)
	}
}

func TestDKIMVerify(t *testing.T) {
	k := testRSAKey(t)
	edPub, edPriv, _ := ed25519.GenerateKey(rand.Reader)

	tests := []struct {
		name      string
		build     func() []byte
		resolver  func() *fakeResolver
		want      DKIMStatus
		wantErr   string
		wantLimit bool
		wantNoDNS bool
	}{
		{name: "relaxed/relaxed verifies", build: func() []byte { return signMessage(t, k, signOpts{canon: "relaxed/relaxed"}) }, want: DKIMPass},
		{name: "simple/simple verifies", build: func() []byte { return signMessage(t, k, signOpts{canon: "simple/simple"}) }, want: DKIMPass},
		{name: "relaxed/simple verifies", build: func() []byte { return signMessage(t, k, signOpts{canon: "relaxed/simple"}) }, want: DKIMPass},
		{
			name: "ed25519 verifies",
			build: func() []byte {
				return signMessage(t, nil, signOpts{alg: "ed25519-sha256", ed: edPriv})
			},
			resolver: func() *fakeResolver {
				return &fakeResolver{records: map[string][]string{"sel._domainkey.example.com": {"v=DKIM1; k=ed25519; p=" + base64.StdEncoding.EncodeToString(edPub)}}}
			},
			want: DKIMPass,
		},
		{
			name: "body changed by one byte fails the body hash before any DNS lookup",
			build: func() []byte {
				m := signMessage(t, k, signOpts{canon: "simple/simple"})
				return []byte(strings.Replace(string(m), "numbers are", "Numbers are", 1))
			},
			want: DKIMFail, wantErr: "body hash", wantNoDNS: true,
		},
		{
			name: "signed header altered fails the signature",
			build: func() []byte {
				m := signMessage(t, k, signOpts{})
				return []byte(strings.Replace(string(m), "Subject: Quarterly", "Subject: Urgent wire", 1))
			},
			want: DKIMFail, wantErr: "signature verification failed",
		},
		{
			name:  "header not listed in h= may change without breaking the signature",
			build: func() []byte { return []byte("X-Relay: added in transit\r\n" + string(signMessage(t, k, signOpts{}))) },
			want:  DKIMPass,
		},
		{name: "expired x= fails", build: func() []byte { return signMessage(t, k, signOpts{extra: "x=1700000000"}) }, want: DKIMFail, wantErr: "expired", wantNoDNS: true},
		{name: "future x= still passes", build: func() []byte { return signMessage(t, k, signOpts{extra: "x=1900000000"}) }, want: DKIMPass},
		{
			name:  "l= never passes",
			build: func() []byte { return signMessage(t, k, signOpts{extra: "l=5"}) },
			want:  DKIMNone, wantLimit: true, wantNoDNS: true,
		},
		{
			name:  "second From header is rejected",
			build: func() []byte { return []byte("From: ceo@victim.example\r\n" + string(signMessage(t, k, signOpts{}))) },
			want:  DKIMPermError, wantErr: "From headers",
		},
		{
			name:     "missing key record is permerror",
			build:    func() []byte { return signMessage(t, k, signOpts{}) },
			resolver: func() *fakeResolver { return &fakeResolver{records: map[string][]string{}} },
			want:     DKIMPermError, wantErr: "no key record",
		},
		{
			name:     "DNS failure is temperror",
			build:    func() []byte { return signMessage(t, k, signOpts{}) },
			resolver: func() *fakeResolver { return &fakeResolver{err: fmt.Errorf("i/o timeout")} },
			want:     DKIMTempError,
		},
		{
			name:  "revoked key (empty p=) is permerror",
			build: func() []byte { return signMessage(t, k, signOpts{}) },
			resolver: func() *fakeResolver {
				return &fakeResolver{records: map[string][]string{"sel._domainkey.example.com": {"v=DKIM1; k=rsa; p="}}}
			},
			want: DKIMPermError, wantErr: "revoked",
		},
		{
			name:  "oversized key response is permerror",
			build: func() []byte { return signMessage(t, k, signOpts{}) },
			resolver: func() *fakeResolver {
				return &fakeResolver{records: map[string][]string{"sel._domainkey.example.com": {strings.Repeat("x", maxDKIMKeyRecordBytes+1)}}}
			},
			want: DKIMPermError, wantErr: "exceeds",
		},
		{
			name:  "wrong key for the signature fails",
			build: func() []byte { return signMessage(t, k, signOpts{}) },
			resolver: func() *fakeResolver {
				other, _ := rsa.GenerateKey(rand.Reader, 2048)
				return &fakeResolver{records: map[string][]string{"sel._domainkey.example.com": {rsaKeyRecord(t, other)}}}
			},
			want: DKIMFail,
		},
		{
			name: "rsa-sha1 is rejected",
			build: func() []byte {
				return []byte(strings.Replace(string(signMessage(t, k, signOpts{})), "a=rsa-sha256", "a=rsa-sha1", 1))
			},
			want: DKIMPermError, wantErr: "unsupported algorithm",
		},
		{
			name: "h= without from is rejected",
			build: func() []byte {
				return []byte(strings.Replace(string(signMessage(t, k, signOpts{})), "h=from:to:subject", "h=to:subject", 1))
			},
			want: DKIMPermError, wantErr: "From",
		},
		{
			name: "duplicate tag is rejected",
			build: func() []byte {
				return []byte(strings.Replace(string(signMessage(t, k, signOpts{})), "d=example.com;", "d=example.com; d=evil.example;", 1))
			},
			want: DKIMPermError, wantErr: "duplicate",
		},
		{
			name: "domain with a slash is rejected before DNS",
			build: func() []byte {
				return []byte(strings.Replace(string(signMessage(t, k, signOpts{})), "d=example.com", "d=a/b.example", 1))
			},
			want: DKIMPermError, wantErr: "invalid d=", wantNoDNS: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := goodResolver(t)
			if tt.resolver != nil {
				r = tt.resolver()
			}
			results := newTestVerifier(r).Verify(context.Background(), tt.build())
			if len(results) != 1 {
				t.Fatalf("got %d results, want 1: %+v", len(results), results)
			}
			got := results[0]
			if got.Status != tt.want {
				t.Fatalf("status = %q (%s), want %q", got.Status, got.Error, tt.want)
			}
			if !strings.Contains(got.Error, tt.wantErr) {
				t.Errorf("error = %q, want it to contain %q", got.Error, tt.wantErr)
			}
			if got.BodyLengthLimited != tt.wantLimit {
				t.Errorf("BodyLengthLimited = %v, want %v", got.BodyLengthLimited, tt.wantLimit)
			}
			if tt.wantNoDNS && r.calls != 0 {
				t.Errorf("made %d DNS lookups, want 0", r.calls)
			}
			if got.Status == DKIMPass && (got.Domain != "example.com" || got.Selector != "sel") {
				t.Errorf("domain/selector = %q/%q", got.Domain, got.Selector)
			}
		})
	}
}

func TestDKIMVerifyDisabledAndUnsigned(t *testing.T) {
	r := &fakeResolver{}
	if got := NewDKIMVerifier(false).Verify(context.Background(), []byte("DKIM-Signature: v=1\r\n\r\n")); got[0].Status != DKIMNone || got[0].HasSignature {
		t.Errorf("disabled = %+v", got)
	}
	got := newTestVerifier(r).Verify(context.Background(), []byte("From: a@example.com\r\n\r\nhi\r\n"))
	if len(got) != 1 || got[0].Status != DKIMNone || got[0].HasSignature {
		t.Errorf("unsigned = %+v", got)
	}
	if r.calls != 0 {
		t.Error("unsigned mail triggered a DNS lookup")
	}
}

func TestDKIMVerifyCapsSignatureCount(t *testing.T) {
	r := &fakeResolver{}
	var b strings.Builder
	for i := 0; i < maxDKIMSignatures+4; i++ {
		b.WriteString("DKIM-Signature: v=2\r\n")
	}
	b.WriteString("From: a@example.com\r\n\r\nhi\r\n")
	got := newTestVerifier(r).Verify(context.Background(), []byte(b.String()))
	if len(got) != maxDKIMSignatures {
		t.Fatalf("verified %d signatures, want cap %d", len(got), maxDKIMSignatures)
	}
}

func TestDKIMVerifyReportsEverySignature(t *testing.T) {
	k := testRSAKey(t)
	good := string(signMessage(t, k, signOpts{}))
	msg := "DKIM-Signature: v=2\r\n" + good
	got := newTestVerifier(goodResolver(t)).Verify(context.Background(), []byte(msg))
	if len(got) != 2 || got[0].Status != DKIMPermError || got[1].Status != DKIMPass {
		t.Fatalf("results = %+v", got)
	}
}

func TestBlankSignatureValueChangesOnlyTheBValue(t *testing.T) {
	in := "DKIM-Signature: v=1; bh=abc=;\r\n\tb=SIG\r\n\tNATURE; d=x.example\r\n"
	want := "DKIM-Signature: v=1; bh=abc=;\r\n\tb=; d=x.example\r\n"
	if got := string(blankSignatureValue([]byte(in))); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	trailing := "DKIM-Signature: v=1; b=SIG\r\n"
	if got := string(blankSignatureValue([]byte(trailing))); got != "DKIM-Signature: v=1; b=\r\n" {
		t.Errorf("got %q", got)
	}
}
