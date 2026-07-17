package tools

import "strings"

// IdentityResolver is a resolve-only view over the operator's keystore for the two closed reference
// namespaces the browser tools inject AT ACTUATION: "identity." (the operator's own PII) and
// "credential." (login secrets the operator authorized the agent to enter). In both cases the
// plaintext never enters the model context, the cloud LLM, the recorded tool-input, or the tool
// output.
//
// It is deliberately NOT a keystore handle: it exposes only Resolve (no List/Get/Set/enumerate), and
// a compliant implementation MUST refuse any reference outside those two namespaces, so it can never
// read provider api keys, wallet_passphrase, or tokens. This is why a scoped resolver is safe where
// attaching a raw keystore to a tool is not (the browser_set_file_input A-1 sandbox guard): the agent
// emits a reference from a closed namespace, never a filesystem path or raw bytes.
type IdentityResolver interface {
	// Resolve maps an identity ("identity.email") or credential ("credential.portal_password")
	// reference to its live value. ok is false for an unknown/empty reference or one outside the
	// allowed namespaces; callers MUST fail loud on !ok and never type an empty string into a form.
	Resolve(ref string) (value string, ok bool)
	// MatchesIdentity reports whether literal is EXACTLY one of the operator's stored IDENTITY values,
	// returning the reference NAME it matched ("identity.full_name") and never the value.
	//
	// The comparison lives behind this port on purpose: the tools layer must never enumerate identity
	// values in order to check one. It asks a yes/no question and gets back the reference to steer with.
	//
	// Identity only, never credentials: a password is never legitimately typed as literal text, and
	// echoing "that is your credential.X" into a refusal would confirm a secret's value to whoever can
	// read the trail. A credential literal is caught by the value-source rules, not by this.
	MatchesIdentity(literal string) (ref string, ok bool)
}

// IdentityRefPrefix and CredentialRefPrefix are the closed namespaces an IdentityResolver will
// resolve. Anything not carrying one of these prefixes is refused before any keystore access (least
// privilege). identity.* holds the operator's own PII; credential.* holds login secrets the operator
// authorized the agent to type into authentication fields.
const (
	IdentityRefPrefix   = "identity."
	CredentialRefPrefix = "credential."
)

// IsIdentityRef reports whether s is a well-formed identity reference (identity.<field>, non-empty
// field). Used by browser tools to decide whether an argument is a reference to resolve vs a literal.
func IsIdentityRef(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, IdentityRefPrefix) && len(s) > len(IdentityRefPrefix)
}

// IsCredentialRef reports whether s is a well-formed credential reference (credential.<field>,
// non-empty field). Login secrets the operator authorized the agent to enter at actuation.
func IsCredentialRef(s string) bool {
	s = strings.TrimSpace(s)
	return strings.HasPrefix(s, CredentialRefPrefix) && len(s) > len(CredentialRefPrefix)
}
