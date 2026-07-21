package tools

import (
	"context"
	"strings"
	"testing"
)

// A reference name passed as literal `text` must be REFUSED, not typed.
//
// Recorded from a real run against a live form: the agent sent
//
//	browser_type {"ref":"e29","text":"identity.first_name"}  -> status=success
//
// so the literal characters "identity.first_name" were typed into a form field and the framework
// reported success. The one-of-sources check counts `text` for PRESENCE only and never inspects its
// CONTENT -- while IsIdentityRef/IsCredentialRef were already here, exported, and applied to the
// identity_ref branch. The guard existed; it was never pointed at this field.
//
// Distinct from the element-shape defect (typing into a non-typeable node, fixed separately): this
// one is the right element with a value that is a reference name rather than a value.
func TestBrowserType_RefusesAReferencePassedAsLiteralText(t *testing.T) {
	tool := &BrowserTypeTool{}
	tctx := &Context{Workspace: t.TempDir()}

	for _, ref := range []string{
		"identity.first_name", // the exact string from the real run
		"identity.email",
		"credential.portal_password",
	} {
		t.Run(ref, func(t *testing.T) {
			res, err := tool.Execute(context.Background(), `{"ref":"e1","text":"`+ref+`"}`, tctx)
			if err != nil {
				t.Fatalf("expected a refusal Result, got a Go error: %v", err)
			}
			if res.Outcome != OutcomeFailed {
				t.Errorf("Outcome = %v, want OutcomeFailed: a misuse must be a structured failure so "+
					"the ledger records it, not a silent success", res.Outcome)
			}
			if !strings.Contains(res.Output, "reference name, not a value") {
				t.Errorf("refusal should explain the misuse, got: %q", res.Output)
			}
			if !strings.Contains(res.Output, "identity_ref") {
				t.Errorf("refusal must name the correct parameter, got: %q", res.Output)
			}
		})
	}
}

// Parity: an ordinary literal must still be accepted. The guard keys on the reference NAMESPACE, so
// real text -- including text that merely mentions a person -- is untouched. Without a browser these
// reach runBrowserAction and fail there for want of an actuator; what matters is that they are NOT
// refused as a misuse first.
func TestBrowserType_OrdinaryLiteralsAreNotRefusedAsMisuse(t *testing.T) {
	tool := &BrowserTypeTool{}
	tctx := &Context{Workspace: t.TempDir()}

	for _, literal := range []string{
		"Jonathan",
		"Senior Software Engineer",
		"my identity is important", // mentions "identity" but is not a reference
	} {
		res, err := tool.Execute(context.Background(), `{"ref":"e1","text":"`+literal+`"}`, tctx)
		if err != nil {
			continue // a params/actuator error is fine; the misuse guard is what must not fire
		}
		if strings.Contains(res.Output, "reference name, not a value") {
			t.Errorf("ordinary literal %q was wrongly refused as a reference misuse", literal)
		}
	}
}
