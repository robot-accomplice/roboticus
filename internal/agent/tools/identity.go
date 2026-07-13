package tools

import "strings"

// IdentityResolver is a resolve-only, identity.*-scoped view over the operator's keystore, used to
// inject the operator's own personal data into a web form AT ACTUATION without the plaintext ever
// entering the model context, the cloud LLM, the recorded tool-input, or the tool output.
//
// It is deliberately NOT a keystore handle: it exposes only Resolve (no List/Get/Set/enumerate), and
// a compliant implementation MUST refuse any reference outside the "identity." namespace, so it can
// never read provider api keys, wallet_passphrase, or tokens. This is why a scoped resolver is safe
// where attaching a raw keystore to a tool is not (the browser_set_file_input A-1 sandbox guard):
// the agent emits a reference from a closed namespace, never a filesystem path or raw bytes.
type IdentityResolver interface {
	// Resolve maps an identity reference ("identity.email") to its live value.
	// ok is false for an unknown/empty reference or one outside the identity namespace;
	// callers MUST fail loud on !ok and never type an empty string into a form.
	Resolve(ref string) (value string, ok bool)
}

// IdentityRefPrefix is the closed namespace an IdentityResolver will resolve. Anything not carrying
// this prefix is refused before any keystore access (least privilege).
const IdentityRefPrefix = "identity."

// IsIdentityRef reports whether s is a well-formed identity reference (identity.<field>, non-empty
// field). Used by browser tools to decide whether an argument is a reference to resolve vs a literal.
func IsIdentityRef(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, IdentityRefPrefix) && len(s) > len(IdentityRefPrefix)
}
