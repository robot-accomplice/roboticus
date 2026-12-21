package mail

import (
	"strings"
)

// AuthResults is what the receiving mail provider recorded about the sender in its own
// Authentication-Results header (RFC 8601). Found is false for every failure to obtain a
// trusted header, and the caller must then treat the sender as NOT authenticated.
type AuthResults struct {
	// Found is true only when a header from the configured authserv-id was located and parsed.
	Found bool
	// SPF, DKIM and DMARC are the lowercase result words ("pass", "fail", "none", ...). Empty when
	// the provider reported no result for that method.
	SPF, DKIM, DMARC string
	// HeaderFromDomain is the DMARC header.from property: the domain the provider evaluated.
	HeaderFromDomain string
	// DKIMDomain is the DKIM header.d property of the result reported in DKIM.
	DKIMDomain string
	// Header is the exact bytes of the header used, folds included, without the final line
	// terminator. It is the audit record: it shows what the provider claimed.
	Header string
}

const authResultsHeader = "authentication-results"

// ParseAuthenticationResults reads the provider's verdict from the raw message. It returns a
// result ONLY from the topmost Authentication-Results header whose authserv-id equals
// authservID (case-insensitive, trimmed). Every other header is ignored.
//
// Position matters. Each server that handles a message PREPENDS its own header, so the topmost
// header is the one the last server added. The sender controls everything below the provider's
// header, and a forged "Authentication-Results: <provider-id>; dmarc=pass" is easy to write.
// Taking the topmost match means the forgery sits below the genuine header and is never read.
// Taking the bottom one, or any "pass" found anywhere, would let the sender vouch for itself.
// This also assumes the provider removes such headers from outside mail before adding its own
// (RFC 8601 section 5); a provider that does not offers no defence here.
//
// It fails closed. An empty authservID, no matching header, or a matching header that does not
// parse all return the zero value. A header it cannot read at all also stops the scan: that
// header MAY be the provider's, and a lower header is exactly what the sender can forge. Only a
// header that reads cleanly and names a DIFFERENT authserv-id lets the scan continue downward.
func ParseAuthenticationResults(raw []byte, authservID string) AuthResults {
	want := strings.TrimSpace(authservID)
	if want == "" {
		return AuthResults{}
	}
	fields, _ := SplitHeaders(raw)
	for _, f := range fields {
		if !strings.EqualFold(f.Name, authResultsHeader) {
			continue
		}
		value := string(f.Raw[strings.IndexByte(string(f.Raw), ':')+1:])
		toks, ok := tokenizeAuthResults(value)
		if !ok {
			return AuthResults{} // unreadable: it MAY be the provider's, so do not look lower
		}
		segs := splitSegments(toks)
		id, ok := authservIDOf(segs[0])
		if !ok {
			return AuthResults{} // same: an unreadable id is not a mismatch
		}
		if !strings.EqualFold(strings.TrimSpace(id), want) {
			continue // another handler's header, below which the provider's may still sit
		}
		res, ok := parseResults(segs[1:])
		if !ok {
			return AuthResults{}
		}
		res.Found = true
		res.Header = strings.TrimRight(string(f.Raw), "\r\n")
		return res
	}
	return AuthResults{}
}

type arKind int

const (
	arWord arKind = iota
	arQuoted
	arEq
	arSemi
)

type arToken struct {
	kind arKind
	val  string
	// spaceBefore is set when whitespace or a comment separated this token from the one before.
	// Unquoted values such as smtp.mailfrom=bounce+a=b@x.example contain "=", so adjacency is
	// what tells a value from the next pair.
	spaceBefore bool
}

// tokenizeAuthResults splits a header value into tokens, dropping comments. Comments and quoted
// strings are consumed whole, so a ";" or "=" inside either never splits anything. It returns
// false for an unterminated comment or quoted string.
func tokenizeAuthResults(s string) ([]arToken, bool) {
	var toks []arToken
	space := true
	for i := 0; i < len(s); {
		switch s[i] {
		case ' ', '\t', '\r', '\n':
			space = true
			i++
		case '(':
			next, ok := skipARComment(s, i)
			if !ok {
				return nil, false
			}
			i = next
			space = true
		case '"':
			val, next, ok := scanARQuoted(s, i)
			if !ok {
				return nil, false
			}
			toks = append(toks, arToken{arQuoted, val, space})
			i = next
			space = false
		case ';':
			toks = append(toks, arToken{arSemi, ";", space})
			space = false
			i++
		case '=':
			toks = append(toks, arToken{arEq, "=", space})
			space = false
			i++
		default:
			start := i
			for i < len(s) && !strings.ContainsRune(" \t\r\n(\";=", rune(s[i])) {
				i++
			}
			toks = append(toks, arToken{arWord, s[start:i], space})
			space = false
		}
	}
	return toks, true
}

func skipARComment(s string, i int) (int, bool) {
	depth := 0
	for ; i < len(s); i++ {
		switch {
		case s[i] == '\\' && i+1 < len(s):
			i++
		case s[i] == '(':
			depth++
		case s[i] == ')':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

func scanARQuoted(s string, i int) (string, int, bool) {
	var b strings.Builder
	for i++; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			i++
			b.WriteByte(s[i])
			continue
		}
		if s[i] == '"' {
			return b.String(), i + 1, true
		}
		b.WriteByte(s[i])
	}
	return "", 0, false
}

func splitSegments(toks []arToken) [][]arToken {
	segs := [][]arToken{nil}
	for _, t := range toks {
		if t.kind == arSemi {
			segs = append(segs, nil)
			continue
		}
		segs[len(segs)-1] = append(segs[len(segs)-1], t)
	}
	return segs
}

// authservIDOf reads "authserv-id [version]" from the first segment.
func authservIDOf(seg []arToken) (string, bool) {
	if len(seg) == 0 || len(seg) > 2 || (seg[0].kind != arWord && seg[0].kind != arQuoted) {
		return "", false
	}
	if len(seg) == 2 && seg[1].kind != arWord {
		return "", false
	}
	return seg[0].val, true
}

type arResult struct {
	result string
	props  map[string]string
}

// parseResults reads the resinfo segments. Any malformed segment fails the whole header.
func parseResults(segs [][]arToken) (AuthResults, bool) {
	byMethod := map[string][]arResult{}
	for _, seg := range segs {
		if len(seg) == 0 || (len(seg) == 1 && seg[0].kind == arWord && strings.EqualFold(seg[0].val, "none")) {
			continue // empty segment, or the RFC 8601 "no-result" form
		}
		method, cur, ok := parseARSegment(seg)
		if !ok {
			return AuthResults{}, false
		}
		byMethod[method] = append(byMethod[method], cur)
	}
	return buildAuthResults(byMethod), true
}

func parseARSegment(seg []arToken) (string, arResult, bool) {
	var method string
	var cur arResult
	for i := 0; i < len(seg); {
		key, val, next, ok := readARKeyValue(seg, i)
		if !ok {
			return "", arResult{}, false
		}
		i = next
		k := strings.ToLower(key)
		if method == "" {
			method, _, _ = strings.Cut(k, "/")
			cur = arResult{result: strings.ToLower(val), props: map[string]string{}}
		} else {
			cur.props[k] = val
		}
	}
	return method, cur, true
}

func readARKeyValue(seg []arToken, i int) (string, string, int, bool) {
	var key strings.Builder
	// A key is one word, or words around a lone "." ("header . d", RFC 8601 allows
	// folding there). Any other run of words is malformed: it would otherwise fuse
	// "dmarc header.from" into one key and hide a missing "=".
	for i < len(seg) && seg[i].kind == arWord &&
		(key.Len() == 0 || !seg[i].spaceBefore || seg[i].val == "." || strings.HasSuffix(key.String(), ".")) {
		key.WriteString(seg[i].val)
		i++
	}
	if key.Len() == 0 || i >= len(seg) || seg[i].kind != arEq {
		return "", "", 0, false
	}
	i++
	if i >= len(seg) || (seg[i].kind != arWord && seg[i].kind != arQuoted) {
		return "", "", 0, false
	}
	val := seg[i].val
	i++
	for i < len(seg) && !seg[i].spaceBefore && seg[i].kind != arQuoted {
		val += seg[i].val
		i++
	}
	return key.String(), val, i, true
}

func buildAuthResults(byMethod map[string][]arResult) AuthResults {
	var res AuthResults
	if r := byMethod["spf"]; len(r) > 0 {
		res.SPF = r[0].result
	}
	if r := byMethod["dmarc"]; len(r) > 0 {
		res.DMARC = r[0].result
		res.HeaderFromDomain = strings.ToLower(r[0].props["header.from"])
	}
	if rs := byMethod["dkim"]; len(rs) > 0 {
		pick := rs[0]
		for _, r := range rs {
			if r.result == "pass" {
				pick = r
				break
			}
		}
		res.DKIM = pick.result
		res.DKIMDomain = strings.ToLower(pick.props["header.d"])
	}
	return res
}
