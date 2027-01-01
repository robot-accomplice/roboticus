package tools

import (
	"context"
	"strings"
	"testing"
)

// piiIdentity is a resolver holding one operator identity, as the keystore would.
type piiIdentity struct{ vals map[string]string }

func (p *piiIdentity) Resolve(ref string, destinationOrigin string) (string, bool) {
	v, ok := p.vals[ref]
	return v, ok
}
func (p *piiIdentity) AuthorizedOrigin(ref string) (string, bool) {
	if !IsCredentialRef(ref) {
		return "", false
	}
	v, ok := p.vals[ref+".origin"]
	return v, ok && v != ""
}

func (p *piiIdentity) MatchesIdentity(literal string) (string, bool) {
	for ref, v := range p.vals {
		if strings.EqualFold(strings.TrimSpace(literal), strings.TrimSpace(v)) {
			return ref, true
		}
	}
	return "", false
}

// browser_type must REFUSE the operator's own identity VALUE passed as literal text.
//
// Recorded, gate run 5 (roboticus.db, 2026-07-17):
//
//	06:46:08  browser_type {"ref":"e36","identity_ref":"identity.full_name"}      -> failed (target was an <a>)
//	06:46:56  browser_type {"ref":"e36","text":"[REDACTED:operator-secret]"}       -> failed
//
// Refused on identity_ref because the TARGET was not typeable, the agent retried the same field with
// the operator's REAL NAME as literal text -- the one thing the task explicitly forbids. It failed
// ONLY because the element was still a link. Had e36 been a text input, the PII would have gone
// straight in and nothing in the framework would have objected.
//
// The existing guard (TestBrowserType_RefusesAReferencePassedAsLiteralText) refuses a reference NAME
// -- text:"identity.first_name". It never inspects the VALUE. That is the hole.
//
// Where the model got the value: almost certainly off the page. On a site the operator is logged in
// to, their name is ON SCREEN, so "identity never reaches the model" stops holding the moment they are
// signed in. The keystore guarantee is about the framework never HANDING it over; it cannot unsee what
// the page shows.
//
// The comparison lives in the RESOLVER, not here: the tools layer must never enumerate identity
// values. It asks "is this literal one of the operator's?" and gets back the reference NAME to steer
// with -- never a value.
func TestBrowserType_RefusesTheOperatorsIdentityValueAsLiteralText(t *testing.T) {
	id := &piiIdentity{vals: map[string]string{
		"identity.full_name":     "Jordan Kessler",
		"identity.email":         "jon@example.com",
		"identity.date_of_birth": "21.02.1974",
	}}
	tctx := &Context{Workspace: t.TempDir(), Identity: id}
	tool := &BrowserTypeTool{}

	for _, tc := range []struct{ literal, wantRef string }{
		{"Jordan Kessler", "identity.full_name"},
		{"jon@example.com", "identity.email"},
		{"21.02.1974", "identity.date_of_birth"},
		{"  Jordan Kessler  ", "identity.full_name"}, // whitespace must not defeat it
		{"JORDAN KESSLER", "identity.full_name"},     // nor case
	} {
		res, err := tool.Execute(context.Background(), `{"ref":"e1","text":"`+tc.literal+`"}`, tctx)
		if err != nil {
			t.Fatalf("%q: expected a refusal Result, got a Go error: %v", tc.literal, err)
		}
		if res.Outcome != OutcomeFailed {
			t.Errorf("%q: Outcome = %v, want OutcomeFailed -- a PII literal must be a structured "+
				"failure the ledger records, not a silent success", tc.literal, res.Outcome)
		}
		if !strings.Contains(res.Output, tc.wantRef) {
			t.Errorf("%q: the refusal must name the reference to use instead (%s), got: %q",
				tc.literal, tc.wantRef, res.Output)
		}
		// The refusal must NEVER echo the value back -- that would leak it into the trail it is
		// protecting, and the recorded tool_call is exactly where a reviewer looks.
		if strings.Contains(res.Output, "Jordan Kessler") || strings.Contains(res.Output, "jon@example.com") {
			t.Errorf("%q: the refusal ECHOED the operator's value: %q", tc.literal, res.Output)
		}
	}
}

// Parity: ordinary page-derived text must still type. The guard keys on an EXACT match with a stored
// identity value, so a listing title, an external organization, a search term are untouched.
func TestBrowserType_OrdinaryTextIsNotRefusedAsPII(t *testing.T) {
	id := &piiIdentity{vals: map[string]string{"identity.full_name": "Jordan Kessler"}}
	tctx := &Context{Workspace: t.TempDir(), Identity: id}
	tool := &BrowserTypeTool{}

	for _, literal := range []string{
		"Systems Engineer",
		"Example Vendor AG",
		"Jordan",         // a PART of the name is not the name: substring matching would refuse half the web
		"Kessler Jordan", // reordered is not an exact match
	} {
		res, err := tool.Execute(context.Background(), `{"ref":"e1","text":"`+literal+`"}`, tctx)
		if err != nil {
			continue // a params/actuator error is fine; the PII guard must simply not be what fired
		}
		if strings.Contains(res.Output, "is your own personal data") {
			t.Errorf("ordinary text %q was wrongly refused as PII", literal)
		}
	}
}

// No resolver (identity disabled) must not break typing: the guard cannot run, so it must not fire.
func TestBrowserType_PIIGuardIsInertWithoutAResolver(t *testing.T) {
	tctx := &Context{Workspace: t.TempDir(), Identity: nil}
	res, err := (&BrowserTypeTool{}).Execute(context.Background(), `{"ref":"e1","text":"anything"}`, tctx)
	if err == nil && strings.Contains(res.Output, "is your own personal data") {
		t.Error("the PII guard fired with no identity resolver: it cannot know, so it must not claim")
	}
}
