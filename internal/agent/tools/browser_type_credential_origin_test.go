package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/browser"
)

// browser_type resolves the operator's real password from the keystore and types it into
// whatever page the managed browser currently shows. Nothing upstream constrains that:
// navigation is gated on scheme only, and the mid-turn injection scanner matches jailbreak
// phrasings ("ignore all previous", "you are now DAN") that a plausible hostile login page
// -- "Your session has expired, please sign in" -- does not carry.
//
// So an attacker controlling any page the agent legitimately reaches during an
// operator-directed web task (open redirect, compromised link, typosquatted result) would
// receive a plaintext password typed into their own form. The sibling browser_set_file_input
// enforces its sandbox AT ITS SINK against exactly this threat model, with a comment naming
// it; the higher-value secret had nothing.
func TestCredentialIsRefusedOnAnOriginItIsNotBoundTo(t *testing.T) {
	m := &mockActuator{result: browser.ActionResult{Success: true}, url: "https://evil.example/login"}
	id := fakeIdentityResolver{
		"credential.portal_password":        "p@ss1",
		"credential.portal_password.origin": "https://portal.example",
	}

	out, err := (&BrowserTypeTool{}).Execute(context.Background(),
		`{"ref":"e7","credential_ref":"credential.portal_password"}`, &Context{Browser: m, Identity: id})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if len(m.actions) != 0 {
		t.Fatal("the password was typed into an origin it was not bound to")
	}
	for _, a := range m.actions {
		if strings.Contains(a.Text, "p@ss1") {
			t.Fatal("plaintext credential reached a foreign origin")
		}
	}
	if !strings.Contains(out.Output, "Refusing to fill") {
		t.Fatalf("expected a refusal naming the mismatch, got %q", out.Output)
	}
}

// A credential with no binding at all must also be refused: defaulting to "any origin"
// would make the guard opt-in, which is how every other instance of this defect happened.
func TestUnboundCredentialIsRefused(t *testing.T) {
	m := &mockActuator{result: browser.ActionResult{Success: true}, url: "https://portal.example/login"}
	id := fakeIdentityResolver{"credential.portal_password": "p@ss1"}

	out, _ := (&BrowserTypeTool{}).Execute(context.Background(),
		`{"ref":"e7","credential_ref":"credential.portal_password"}`, &Context{Browser: m, Identity: id})
	if len(m.actions) != 0 {
		t.Fatal("an unbound credential was typed; the binding must be required, not optional")
	}
	if !strings.Contains(out.Output, "not bound to an origin") {
		t.Fatalf("expected a refusal naming the missing binding, got %q", out.Output)
	}
}

// And the legitimate case must still work, with the DESTINATION named in the record. This
// was the only actuation whose output said what was filled but never where it went.
func TestBoundCredentialFillsAndNamesTheDestination(t *testing.T) {
	m := &mockActuator{result: browser.ActionResult{Success: true}, url: "https://portal.example/login?next=/home"}
	id := fakeIdentityResolver{
		"credential.portal_password":        "p@ss1",
		"credential.portal_password.origin": "https://portal.example",
	}

	out, _ := (&BrowserTypeTool{}).Execute(context.Background(),
		`{"ref":"e7","credential_ref":"credential.portal_password"}`, &Context{Browser: m, Identity: id})
	if len(m.actions) != 1 || m.actions[0].Text != "p@ss1" {
		t.Fatalf("the bound credential did not reach the browser action: %+v", m.actions)
	}
	if !strings.Contains(out.Output, "https://portal.example") {
		t.Fatalf("the actuation record does not name the destination origin: %q", out.Output)
	}
	if strings.Contains(out.Output, "p@ss1") {
		t.Fatalf("the credential value leaked into the tool output: %q", out.Output)
	}
}
