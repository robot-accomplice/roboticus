package channel

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"roboticus/internal/mail"
)

// DKIMStatus is the outcome of verifying one DKIM-Signature header (RFC 6376 / RFC 8601 words).
type DKIMStatus string

const (
	DKIMPass      DKIMStatus = "pass"
	DKIMFail      DKIMStatus = "fail"
	DKIMNone      DKIMStatus = "none"
	DKIMTempError DKIMStatus = "temperror"
	DKIMPermError DKIMStatus = "permerror"
)

const (
	// maxDKIMSignatures bounds the signatures verified per message. Each costs a DNS lookup and a
	// signature check, and the sender picks how many to attach. Signatures past the cap are
	// ignored: they cannot add a pass.
	maxDKIMSignatures = 5
	// maxDKIMKeyRecordBytes bounds the total TXT data accepted for one key. A real RSA-4096 key
	// record is under 1 KiB, so a larger answer is hostile or broken.
	maxDKIMKeyRecordBytes = 4096
	// minDKIMRSABits is the RFC 8301 floor. Shorter RSA keys can be factored.
	minDKIMRSABits = 1024
	// dkimLookupTimeout bounds one key lookup so a slow DNS server cannot stall the poll loop.
	dkimLookupTimeout = 5 * time.Second
)

// DKIMResult holds the outcome of verifying one DKIM-Signature header.
type DKIMResult struct {
	HasSignature bool       `json:"has_signature"`
	Status       DKIMStatus `json:"status"`
	Domain       string     `json:"domain,omitempty"`
	Selector     string     `json:"selector,omitempty"`
	// Error is the reason for any status other than pass.
	Error string `json:"error,omitempty"`
	// BodyLengthLimited records that the signature carried an l= tag. See verifyOne.
	BodyLengthLimited bool `json:"body_length_limited,omitempty"`
}

// TXTResolver looks up TXT records. *net.Resolver satisfies it. Tests supply their own so that
// verification never touches the network.
type TXTResolver interface {
	LookupTXT(ctx context.Context, name string) ([]string, error)
}

// DKIMVerifier implements RFC 6376 DKIM signature verification over the raw message bytes.
type DKIMVerifier struct {
	enabled bool
	// Resolver fetches key records. Defaults to the system resolver.
	Resolver TXTResolver
	// Now supplies the clock for x= expiry. Defaults to time.Now.
	Now func() time.Time
}

// NewDKIMVerifier creates a DKIM verifier.
func NewDKIMVerifier(enabled bool) *DKIMVerifier {
	return &DKIMVerifier{enabled: enabled, Resolver: net.DefaultResolver, Now: time.Now}
}

// Verify checks every DKIM-Signature in raw (up to maxDKIMSignatures) and returns one result per
// signature, in header order. A message with none returns a single DKIMNone result.
func (v *DKIMVerifier) Verify(ctx context.Context, raw []byte) []DKIMResult {
	if !v.enabled {
		return []DKIMResult{{Status: DKIMNone}}
	}
	fields, body := mail.SplitHeaders(raw)
	var sigIdx []int
	froms := 0
	for i, f := range fields {
		switch strings.ToLower(f.Name) {
		case "dkim-signature":
			sigIdx = append(sigIdx, i)
		case "from":
			froms++
		}
	}
	if len(sigIdx) == 0 {
		return []DKIMResult{{Status: DKIMNone}}
	}
	if len(sigIdx) > maxDKIMSignatures {
		sigIdx = sigIdx[:maxDKIMSignatures]
	}
	// DKIM picks the BOTTOM-most From header when h= lists "from" once, but the mail parser
	// takes the TOP-most one. With two From headers an attacker signs a mail from a domain
	// they control, then prepends a From for the victim: the signature still verifies and the
	// parser reads the forged sender. RFC 7489 section 6.6.1 says reject such mail.
	if froms != 1 {
		return []DKIMResult{{HasSignature: true, Status: DKIMPermError, Error: fmt.Sprintf("message has %d From headers, want exactly 1", froms)}}
	}
	if len(raw) > mail.MaxRawMessageBytes {
		return []DKIMResult{{HasSignature: true, Status: DKIMPermError, Error: "message too large to verify"}}
	}

	bodies := map[string][]byte{}
	results := make([]DKIMResult, 0, len(sigIdx))
	for _, i := range sigIdx {
		results = append(results, v.verifyOne(ctx, fields, i, body, bodies))
	}
	return results
}

type dkimSig struct {
	alg        string
	hdrCanon   string
	bodyCanon  string
	domain     string
	selector   string
	signedHdrs []string
	bodyHash   []byte
	signature  []byte
	hasLength  bool
	expires    time.Time
}

func (v *DKIMVerifier) verifyOne(ctx context.Context, fields []mail.HeaderField, idx int, body []byte, bodies map[string][]byte) DKIMResult {
	sig, err := parseDKIMSignature(fields[idx].Raw)
	res := DKIMResult{HasSignature: true}
	if sig != nil {
		res.Domain, res.Selector = sig.domain, sig.selector
	}
	if err != nil {
		res.Status, res.Error = DKIMPermError, err.Error()
		return res
	}
	if !sig.expires.IsZero() && v.Now().After(sig.expires) {
		res.Status, res.Error = DKIMFail, "signature expired (x=)"
		return res
	}
	// An l= tag means the signature covers only the first l bytes of the body. Anything the
	// sender appends after that point is unsigned, so a valid l= signature on a harmless message
	// can be replayed with attacker text appended. It is never a pass. It is not a failure
	// either: the signature is genuine, it just proves too little.
	if sig.hasLength {
		res.Status, res.BodyLengthLimited = DKIMNone, true
		res.Error = "signature carries l=: it covers only part of the body"
		return res
	}

	// Body hash first (RFC 6376 section 6.1.3): it needs no network, so a tampered body is
	// rejected before it can cost a DNS lookup.
	canon, ok := bodies[sig.bodyCanon]
	if !ok {
		canon = canonicalBody(body, sig.bodyCanon)
		bodies[sig.bodyCanon] = canon
	}
	if sum := sha256.Sum256(canon); !bytes.Equal(sum[:], sig.bodyHash) {
		res.Status, res.Error = DKIMFail, "body hash mismatch"
		return res
	}

	key, status, err := v.fetchKey(ctx, sig)
	if err != nil {
		res.Status, res.Error = status, err.Error()
		return res
	}
	digest := sha256.Sum256(headerHashInput(fields, idx, sig))
	if !key.verify(digest[:], sig.signature) {
		res.Status, res.Error = DKIMFail, "signature verification failed"
		return res
	}
	res.Status = DKIMPass
	return res
}

// parseDKIMSignature reads a DKIM-Signature header field (RFC 6376 section 3.5). The returned
// signature may be partly filled when the error is set, so the caller can still report the
// domain and selector.
func parseDKIMSignature(rawField []byte) (*dkimSig, error) {
	_, value, _ := strings.Cut(string(rawField), ":")
	value = strings.NewReplacer("\r", "", "\n", "").Replace(value)
	tags, ok := parseDKIMTags(value)
	if !ok {
		return nil, errors.New("duplicate tag in DKIM-Signature")
	}
	sig := &dkimSig{domain: strings.ToLower(tags["d"]), selector: tags["s"]}
	if tags["v"] != "1" {
		return sig, errors.New("unsupported DKIM version")
	}
	switch sig.alg = strings.ToLower(tags["a"]); sig.alg {
	case "rsa-sha256", "ed25519-sha256":
	default:
		// rsa-sha1 is forbidden by RFC 8301: SHA-1 collisions are practical.
		return sig, fmt.Errorf("unsupported algorithm %q", tags["a"])
	}
	if !validDNSLabels(sig.domain) || !validDNSLabels(tags["s"]) {
		return sig, errors.New("invalid d= or s=")
	}
	hc, bc, _ := strings.Cut(strings.ToLower(tags["c"]), "/")
	if hc == "" {
		hc = "simple"
	}
	if bc == "" {
		bc = "simple"
	}
	if (hc != "simple" && hc != "relaxed") || (bc != "simple" && bc != "relaxed") {
		return sig, errors.New("unsupported canonicalization")
	}
	sig.hdrCanon, sig.bodyCanon = hc, bc
	for _, h := range strings.Split(tags["h"], ":") {
		if h = strings.TrimSpace(h); h != "" {
			sig.signedHdrs = append(sig.signedHdrs, h)
		}
	}
	signsFrom := false
	for _, h := range sig.signedHdrs {
		signsFrom = signsFrom || strings.EqualFold(h, "from")
	}
	if !signsFrom {
		return sig, errors.New("h= does not cover From")
	}
	var err error
	if sig.bodyHash, err = base64.StdEncoding.DecodeString(stripSpace(tags["bh"])); err != nil || len(sig.bodyHash) == 0 {
		return sig, errors.New("invalid bh=")
	}
	if sig.signature, err = base64.StdEncoding.DecodeString(stripSpace(tags["b"])); err != nil || len(sig.signature) == 0 {
		return sig, errors.New("invalid b=")
	}
	_, sig.hasLength = tags["l"]
	if x, has := tags["x"]; has {
		secs, err := strconv.ParseInt(x, 10, 64)
		if err != nil {
			return sig, errors.New("invalid x=")
		}
		sig.expires = time.Unix(secs, 0)
	}
	return sig, nil
}

// parseDKIMTags parses "tag=value; tag=value". It returns false on a repeated tag: RFC 6376
// section 3.2 makes that invalid, and last-wins would let an attacker choose which copy counts.
func parseDKIMTags(value string) (map[string]string, bool) {
	tags := make(map[string]string)
	for _, part := range strings.Split(value, ";") {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		name := strings.TrimSpace(kv[0])
		if _, dup := tags[name]; dup {
			return nil, false
		}
		tags[name] = strings.TrimSpace(kv[1])
	}
	return tags, true
}

func stripSpace(s string) string {
	return strings.NewReplacer(" ", "", "\t", "").Replace(s)
}

// validDNSLabels accepts letters, digits, "-" and "." only. d= and s= are attacker-supplied and
// become part of a DNS query name.
func validDNSLabels(s string) bool {
	if s == "" || len(s) > 253 {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '.' {
			return false
		}
	}
	return true
}

type dkimKey struct {
	rsa *rsa.PublicKey
	ed  ed25519.PublicKey
}

func (k dkimKey) verify(digest, sig []byte) bool {
	if k.rsa != nil {
		return rsa.VerifyPKCS1v15(k.rsa, crypto.SHA256, digest, sig) == nil
	}
	return ed25519.Verify(k.ed, digest, sig)
}

// fetchKey reads the selector._domainkey TXT record. A missing record is permanent (permerror);
// any other lookup failure may clear on retry (temperror).
func (v *DKIMVerifier) fetchKey(ctx context.Context, sig *dkimSig) (dkimKey, DKIMStatus, error) {
	name := sig.selector + "._domainkey." + sig.domain
	ctx, cancel := context.WithTimeout(ctx, dkimLookupTimeout)
	defer cancel()
	txts, err := v.Resolver.LookupTXT(ctx, name)
	if err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) && dnsErr.IsNotFound {
			return dkimKey{}, DKIMPermError, fmt.Errorf("no key record at %s", name)
		}
		return dkimKey{}, DKIMTempError, fmt.Errorf("DNS TXT lookup for %s: %w", name, err)
	}
	total := 0
	for _, t := range txts {
		total += len(t)
	}
	if total > maxDKIMKeyRecordBytes {
		return dkimKey{}, DKIMPermError, fmt.Errorf("key response for %s exceeds %d bytes", name, maxDKIMKeyRecordBytes)
	}
	for _, txt := range txts {
		tags, ok := parseDKIMTags(txt)
		if !ok || (tags["v"] != "" && tags["v"] != "DKIM1") {
			continue
		}
		p, hasP := tags["p"]
		if !hasP {
			continue
		}
		if stripSpace(p) == "" {
			return dkimKey{}, DKIMPermError, fmt.Errorf("key at %s is revoked (empty p=)", name)
		}
		der, err := base64.StdEncoding.DecodeString(stripSpace(p))
		if err != nil {
			continue
		}
		kind := strings.ToLower(tags["k"])
		if kind == "" {
			kind = "rsa"
		}
		switch {
		case kind == "rsa" && sig.alg == "rsa-sha256":
			pub, err := x509.ParsePKIXPublicKey(der)
			rsaPub, isRSA := pub.(*rsa.PublicKey)
			if err != nil || !isRSA {
				continue
			}
			if rsaPub.N.BitLen() < minDKIMRSABits {
				return dkimKey{}, DKIMPermError, fmt.Errorf("RSA key at %s is under %d bits", name, minDKIMRSABits)
			}
			return dkimKey{rsa: rsaPub}, "", nil
		case kind == "ed25519" && sig.alg == "ed25519-sha256":
			// RFC 8463: p= is the raw 32-byte key, not a PKIX structure.
			if len(der) != ed25519.PublicKeySize {
				continue
			}
			return dkimKey{ed: ed25519.PublicKey(der)}, "", nil
		}
	}
	return dkimKey{}, DKIMPermError, fmt.Errorf("no usable %s key at %s", sig.alg, name)
}

// headerHashInput builds the data a signature covers (RFC 6376 section 3.7): the headers named
// in h=, each chosen from the bottom up, then the DKIM-Signature itself with an empty b= and no
// trailing line break.
func headerHashInput(fields []mail.HeaderField, sigIdx int, sig *dkimSig) []byte {
	var out []byte
	used := map[int]bool{sigIdx: true}
	for _, name := range sig.signedHdrs {
		for i := len(fields) - 1; i >= 0; i-- {
			if !used[i] && strings.EqualFold(fields[i].Name, name) {
				used[i] = true
				out = append(out, canonicalHeader(fields[i].Raw, sig.hdrCanon)...)
				break
			}
		}
	}
	own := canonicalHeader(blankSignatureValue(fields[sigIdx].Raw), sig.hdrCanon)
	return append(out, bytes.TrimSuffix(own, []byte("\r\n"))...)
}

// blankSignatureValue empties the b= tag value and leaves every other byte alone, because the
// signature was computed over the header exactly as it looked before b= was filled in.
func blankSignatureValue(raw []byte) []byte {
	colon := bytes.IndexByte(raw, ':')
	head, rest := raw[:colon+1], raw[colon+1:]
	var out bytes.Buffer
	out.Write(head)
	for i, part := range bytes.Split(rest, []byte(";")) {
		if i > 0 {
			out.WriteByte(';')
		}
		name, _, hasEq := bytes.Cut(part, []byte("="))
		if hasEq && string(bytes.TrimSpace(name)) == "b" {
			out.Write(name)
			out.WriteByte('=')
			// Keep a trailing line break: it is not part of the value.
			out.Write(part[len(bytes.TrimRight(part, "\r\n")):])
			continue
		}
		out.Write(part)
	}
	return out.Bytes()
}

// canonicalHeader applies RFC 6376 section 3.4.1 or 3.4.2 to one header field.
func canonicalHeader(raw []byte, mode string) []byte {
	if mode == "simple" {
		return raw
	}
	name, value, _ := bytes.Cut(raw, []byte(":"))
	value = bytes.ReplaceAll(bytes.ReplaceAll(value, []byte("\r"), nil), []byte("\n"), nil)
	out := append(bytes.ToLower(bytes.TrimSpace(name)), ':')
	out = append(out, collapseWSP(bytes.TrimSpace(value))...)
	return append(out, '\r', '\n')
}

// collapseWSP replaces each run of spaces and tabs with one space.
func collapseWSP(b []byte) []byte {
	out := make([]byte, 0, len(b))
	for i := 0; i < len(b); i++ {
		if b[i] == ' ' || b[i] == '\t' {
			for i+1 < len(b) && (b[i+1] == ' ' || b[i+1] == '\t') {
				i++
			}
			out = append(out, ' ')
			continue
		}
		out = append(out, b[i])
	}
	return out
}

// canonicalBody applies RFC 6376 section 3.4.3 or 3.4.4. Both drop trailing empty lines. An
// empty simple body becomes one CRLF; an empty relaxed body stays empty.
func canonicalBody(body []byte, mode string) []byte {
	lines := bytes.Split(body, []byte("\r\n"))
	for len(lines) > 0 && len(bytes.TrimRight(lines[len(lines)-1], " \t")) == 0 && (mode == "relaxed" || len(lines[len(lines)-1]) == 0) {
		lines = lines[:len(lines)-1]
	}
	if len(lines) == 0 {
		if mode == "simple" {
			return []byte("\r\n")
		}
		return nil
	}
	var out []byte
	for _, l := range lines {
		if mode == "relaxed" {
			l = collapseWSP(bytes.TrimRight(l, " \t"))
		}
		out = append(append(out, l...), '\r', '\n')
	}
	return out
}
