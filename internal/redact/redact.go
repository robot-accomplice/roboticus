// Package redact is the domain-agnostic secret/PII redaction utility for untrusted content. It lives
// below both internal/agent/tools and internal/api/routes so the HTTP browser route can scrub CDP
// output without importing the agent package (which the routes->agent architecture boundary forbids).
package redact

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
)

// Secret redaction for untrusted tool/route output — the native-governance (key-safety) control for
// v1.6.0 web actuation. Browser page content and JS-eval results are attacker-influenced and routinely
// carry credentials (API keys in page JSON, bearer/JWT tokens, cookies/localStorage via
// browser_evaluate, and the operator's OWN secrets echoed back after a browser_type). Without scrubbing,
// those flow verbatim into the model context, the logs, and the persisted transcript. RedactSecrets
// removes them before that happens; it is applied to the browser read/eval tools and the /api/browser route.

const minLiteralSecretLen = 8

var (
	secretValuesMu sync.RWMutex
	secretValues   []string // the operator's own literal secrets (keystore/config) to scrub exactly

	identityValuesMu sync.RWMutex
	identityValues   []*regexp.Regexp // operator identity values as word-boundary matchers, NO length floor

	credentialValuesMu sync.RWMutex
	credentialValues   []string // operator login secrets scrubbed as EXACT substrings, NO length floor
)

// RegisterIdentityValues installs the operator's identity field values (name, address, ZIP, country,
// etc.) as case-insensitive WORD-BOUNDARY scrub matchers with NO length floor. Unlike RegisterSecretValues,
// short identity values (first name, ZIP, 2-letter country/state code) must still be scrubbed if a page
// echoes them back after a browser_type identity_ref fill — but word boundaries avoid over-scrubbing a
// short value inside an unrelated word ("US" must not redact "USE"). Called once at daemon boot.
func RegisterIdentityValues(vals []string) {
	seen := make(map[string]struct{})
	out := make([]*regexp.Regexp, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		re, err := regexp.Compile(`(?i)\b` + regexp.QuoteMeta(v) + `\b`)
		if err != nil {
			continue
		}
		out = append(out, re)
	}
	identityValuesMu.Lock()
	identityValues = out
	identityValuesMu.Unlock()
}

// RegisterCredentialValues installs the operator's login secret values (credential.* keystore
// references) so RedactSecrets scrubs any that a page echoes back after a browser_type credential_ref
// fill. Unlike RegisterSecretValues there is NO length floor — a short password must still be scrubbed
// — and unlike RegisterIdentityValues the match is EXACT-SUBSTRING, not word-boundary, because a
// password may contain non-word characters (@, !, /) for which word boundaries would not fire. Called
// once at daemon boot.
func RegisterCredentialValues(vals []string) {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	credentialValuesMu.Lock()
	credentialValues = out
	credentialValuesMu.Unlock()
}

// RegisterSecretValues installs the operator's literal secret values (from the keystore/config) so
// RedactSecrets can scrub any that a page echoes back verbatim. Called once at daemon boot. Values
// shorter than minLiteralSecretLen are ignored (too short to be a credential, high false-positive).
func RegisterSecretValues(vals []string) {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(vals))
	for _, v := range vals {
		if len(v) < minLiteralSecretLen {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	secretValuesMu.Lock()
	secretValues = out
	secretValuesMu.Unlock()
}

// secretPatterns are well-defined credential token formats. Deliberately precise (not a broad
// high-entropy heuristic) to avoid redacting legitimate page content (hashes, ids, base64 images).
// The keyword/value forms (secret_kv, session_cookie) capture the key+delimiter in group 1 and
// replace ONLY the value (repl "${1}[REDACTED:…]"), so redacting inside a JSON envelope keeps the
// JSON well-formed (the surrounding quotes and structure survive). Fixed-prefix token formats have
// no group and replace the whole match.
var secretPatterns = []struct {
	name string
	re   *regexp.Regexp
	repl string
}{
	{"jwt", regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), "[REDACTED:jwt]"},
	{"openai_key", regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`), "[REDACTED:openai_key]"},
	{"aws_access_key", regexp.MustCompile(`AKIA[0-9A-Z]{16}`), "[REDACTED:aws_access_key]"},
	{"github_token", regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`), "[REDACTED:github_token]"},
	{"slack_token", regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`), "[REDACTED:slack_token]"},
	{"google_api_key", regexp.MustCompile(`AIza[0-9A-Za-z_-]{30,}`), "[REDACTED:google_api_key]"},
	{"bearer", regexp.MustCompile(`(?i)bearer\s+[A-Za-z0-9._~+/-]{16,}=*`), "[REDACTED:bearer]"},
	{"secret_kv", regexp.MustCompile(`(?i)((?:api[_-]?key|secret|token|password|passwd|pwd|access[_-]?key|private[_-]?key)["']?\s*[:=]\s*["']?)[A-Za-z0-9._~+/\-]{12,}`), "${1}[REDACTED:secret_kv]"},
	{"session_cookie", regexp.MustCompile(`(?i)((?:PHPSESSID|JSESSIONID|connect\.sid|sessionid|csrf[_-]?token|xsrf[_-]?token|__Host-[A-Za-z0-9_-]+|__Secure-[A-Za-z0-9_-]+|[A-Za-z0-9_.-]*session[A-Za-z0-9_.-]*)["']?\s*[:=]\s*["']?)[A-Za-z0-9%._~+/\-]{12,}`), "${1}[REDACTED:session_cookie]"},
}

// Redaction is DIRECTIONAL. There are two scrubs here, and using the wrong one is a defect in either
// direction, so the difference is stated once, here, rather than re-decided at each call site.
//
//   - Credentials: things that must never come to rest ANYWHERE -- the operator's literal secrets,
//     their login credentials, and well-known credential token formats. Nothing legitimate is lost by
//     removing them, so this scrub is always safe and is applied unconditionally at the sinks.
//
//   - RedactSecrets: Credentials PLUS the operator's IDENTITY values (name, address, ZIP, country).
//     Identity scrubbing is correct for content arriving FROM an untrusted remote -- a page echoing
//     your address back after a browser_type must not carry it onward -- and WRONG for the agent's
//     own durable memory, where the operator's facts are precisely the point. Scrubbing identity into
//     local memory would turn "the operator lives in Springfield" into "[REDACTED] lives in [REDACTED]":
//     not a safer memory, a destroyed one, and a violation of the operator's autonomy over where
//     their own data lives.
//
// Sinks (durable local storage, model context) take Credentials. Untrusted-remote INPUT paths (the
// browser read/eval tools, the /api/browser route) take RedactSecrets.

// Credentials scrubs values that must never come to rest anywhere and returns the redacted string
// plus the rule names that fired (for RCA / Rule 14 recorded state). Operator IDENTITY is deliberately
// left intact; see the note above for why that is a correctness requirement and not an oversight.
func Credentials(s string) (string, []string) {
	if s == "" {
		return s, nil
	}
	var hits []string
	secretValuesMu.RLock()
	vals := secretValues
	secretValuesMu.RUnlock()
	for _, v := range vals {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, "[REDACTED:operator-secret]")
			hits = appendUnique(hits, "operator_secret")
		}
	}
	credentialValuesMu.RLock()
	cvals := credentialValues
	credentialValuesMu.RUnlock()
	for _, v := range cvals {
		if strings.Contains(s, v) {
			s = strings.ReplaceAll(s, v, "[REDACTED:operator-credential]")
			hits = appendUnique(hits, "operator_credential")
		}
	}
	for _, p := range secretPatterns {
		if p.re.MatchString(s) {
			s = p.re.ReplaceAllString(s, p.repl)
			hits = appendUnique(hits, p.name)
		}
	}
	return s, hits
}

// RedactSecrets scrubs credentials AND operator identity. It is the scrub for content arriving from
// an untrusted remote. Literal operator secrets are scrubbed first (exact match), then identity
// values as word-boundary matchers, then well-known credential token patterns.
func RedactSecrets(s string) (string, []string) {
	if s == "" {
		return s, nil
	}
	s, hits := Credentials(s)
	identityValuesMu.RLock()
	ivals := identityValues
	identityValuesMu.RUnlock()
	for _, re := range ivals {
		if re.MatchString(s) {
			s = re.ReplaceAllString(s, "[REDACTED:operator-secret]")
			hits = appendUnique(hits, "operator_secret")
		}
	}
	return s, hits
}

// RedactCookieValues blanks cookie values in a CDP Network.getCookies envelope
// ({"cookies":[{"name":..,"value":..}]}). A cookie value is a session credential regardless of its
// NAME, and it sits under a dedicated "value" key that the credential token patterns (which key on
// name<delimiter>value) structurally cannot match. Redacting it at the envelope level is a STRUCTURAL
// scrub, not a brittle name regex: it keys on the cookie SHAPE, so no cookie name has to be enumerated
// and no legitimate page content is touched. Non-envelope input is returned unchanged (a no-op), so
// this is safe to apply on the cookies route without coupling to any specific cookie name.
func RedactCookieValues(data []byte) []byte {
	var env struct {
		Cookies []map[string]json.RawMessage `json:"cookies"`
	}
	if err := json.Unmarshal(data, &env); err != nil || len(env.Cookies) == 0 {
		return data
	}
	changed := false
	for _, c := range env.Cookies {
		if _, ok := c["value"]; ok {
			c["value"] = json.RawMessage(`"[REDACTED:cookie]"`)
			changed = true
		}
	}
	if !changed {
		return data
	}
	out, err := json.Marshal(env)
	if err != nil {
		return data
	}
	return out
}

// RedactToolInput scrubs credential shapes and registered operator literals from a tool's INPUT
// arguments before they are persisted to a durable/audit sink (the tool_calls record, the approval
// row, turn diagnostics). The tool has already executed with the REAL arguments; only the recorded
// copy is redacted, so a pasted API key or (once operator profile facts are registered) personal data
// typed into a form does not persist verbatim into state.db, logs, or the transcript.
func RedactToolInput(args string) string {
	red, _ := RedactSecrets(args)
	return red
}

func appendUnique(xs []string, x string) []string {
	for _, e := range xs {
		if e == x {
			return xs
		}
	}
	return append(xs, x)
}

// KeystoreValues is the minimal read surface RefreshFromKeystore needs, so any holder of a
// keystore can re-arm redaction without importing the agent or daemon packages.
type KeystoreValues interface {
	List() []string
	GetOrEmpty(name string) string
}

// RefreshFromKeystore re-registers every scrub matcher from the CURRENT keystore contents.
// It must run after ANY keystore mutation, not only at boot.
//
// Registration used to happen once during daemon start, reading the keystore at that moment.
// But the keystore is mutated at runtime -- the dashboard and workspace routes write new
// provider keys into the live instance -- and nothing refreshed the matchers. A key added
// mid-session was therefore fully resolvable and in use while ABSENT from redaction: any page
// echoing it, any persisted tool input, any browser read-back carried it in the clear until
// the next restart. That window is exactly when an operator is most likely to be pasting a
// fresh credential.
//
// identityPrefix/credentialPrefix name the keystore prefixes whose values additionally get
// no-length-floor scrubs, because the 8-char floor on RegisterSecretValues silently skips a
// short first name, a ZIP, a 2-letter country code, or a short password.
func RefreshFromKeystore(ks KeystoreValues, identityPrefix, credentialPrefix string) {
	if ks == nil {
		return
	}
	names := ks.List()
	vals := make([]string, 0, len(names))
	var identityVals, credentialVals []string
	for _, name := range names {
		v := ks.GetOrEmpty(name)
		lower := strings.ToLower(name)
		if identityPrefix != "" && strings.HasPrefix(lower, identityPrefix) {
			// Identity values belong ONLY in identityValues (scrubbed by RedactSecrets
			// on untrusted remote inputs), never in secretValues (which Credentials()
			// scrubs unconditionally on local tool outputs and memory).
			identityVals = append(identityVals, v)
			continue
		}
		vals = append(vals, v)
		if credentialPrefix != "" && strings.HasPrefix(lower, credentialPrefix) {
			credentialVals = append(credentialVals, v)
		}
	}
	RegisterSecretValues(vals)
	RegisterIdentityValues(identityVals)
	RegisterCredentialValues(credentialVals)
}

// Keystore name prefixes whose values additionally receive no-length-floor scrubbing.
// Defined HERE, not in the agent package, so every caller that must re-arm redaction --
// including internal/api/routes, which is forbidden from importing the agent -- shares one
// definition. Duplicating them as literals at a call site silently disables the no-floor
// scrub when they drift, which is a leak that shows up as nothing at all.
const (
	IdentityKeyPrefix   = "identity."
	CredentialKeyPrefix = "credential."
)
