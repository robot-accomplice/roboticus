package pipeline

import "testing"

// Live over-fire (2026-06-10 brittle-phrase sweep): a legitimately-requested
// template ("give me a meeting-notes template") produced bracketed [Title]/
// [Date]/[Names] fields and was rejected/retried to exhaustion. When the prompt
// asks for a template/skeleton/form, placeholders ARE the deliverable.
func TestPlaceholderContentGuard_ExemptsRequestedTemplates(t *testing.T) {
	g := &PlaceholderContentGuard{}
	template := "Here's a meeting-notes template:\n\n# [Title]\nDate: [Date]\nAttendees: [Names]\n\n## Agenda\n- [Item]"

	// Without context (or a non-template prompt): unchanged behavior — rejected.
	if r := g.Check(template); r.Passed {
		t.Fatal("precondition: placeholder template is rejected by the bare Check")
	}
	if r := g.CheckWithContext(template, &GuardContext{UserPrompt: "summarize the meeting notes I pasted"}); r.Passed {
		t.Fatal("non-template prompt must keep the placeholder rejection")
	}

	// With an explicit template request: exempt.
	for _, prompt := range []string{
		"give me a meeting-notes template",
		"create a blank skeleton I can fill in later",
		"draft a reusable boilerplate for status updates with placeholders",
	} {
		if r := g.CheckWithContext(template, &GuardContext{UserPrompt: prompt}); !r.Passed {
			t.Errorf("template request %q must exempt placeholders: %s", prompt, r.Reason)
		}
	}

	// Genuine regurgitation on a non-template task still fails.
	bad := "## Objective\nInsert the main topic here.\n[describe the approach]"
	if r := g.CheckWithContext(bad, &GuardContext{UserPrompt: "write the Q2 incident report"}); r.Passed {
		t.Fatal("regurgitated boilerplate on a real task must still be rejected")
	}
}
