package agent

import (
	"context"
	"testing"
)

// KOP-400: on loyd a "show me the draft" turn loaded search_mail through
// request_tools, but not read_mail. The model could find uid 1 in Drafts and could
// not open it, so it called search_mail five more times and ran for 308 s. Each
// extra request_tools round trip also changes the tool list, which on the local
// model forces a full prompt re-read. Loading one mail read tool must load the
// whole read family, so the model can finish a find-then-open task in one hydration.
func TestBuildRequestToolsHook_LoadsMailReadCompanions(t *testing.T) {
	reg := NewToolRegistry()
	for _, n := range []string{"search_mail", "read_mail", "list_mail_folders", "send_email"} {
		reg.Register(&namedTestTool{name: n})
	}
	session := NewSession("sess-mail", "agent-1", "TestBot")

	loaded, unknown := buildRequestToolsHook(context.Background(), session, reg, nil)([]string{"search_mail"})
	if len(unknown) != 0 {
		t.Fatalf("unexpected unknown names: %v", unknown)
	}

	surface := map[string]bool{}
	for _, d := range session.SelectedToolDefs() {
		surface[d.Function.Name] = true
	}
	for _, want := range []string{"search_mail", "read_mail", "list_mail_folders"} {
		if !surface[want] {
			t.Fatalf("request_tools [search_mail] must also load %s; surface=%v loaded=%v", want, surface, loaded)
		}
	}
	// A read request must not widen the surface with a write tool the model did not ask for.
	if surface["send_email"] {
		t.Fatalf("a mail read request must not load send_email; surface=%v", surface)
	}
}

// A companion that the turn may not use stays off a read-only surface; the
// expansion must go through the same read-only check as a named request.
func TestBuildRequestToolsHook_CompanionsRespectReadOnlySurface(t *testing.T) {
	reg := NewToolRegistry()
	for _, n := range []string{"search_mail", "read_mail", "list_mail_folders"} {
		reg.Register(&namedTestTool{name: n})
	}
	session := NewSession("sess-mail-ro", "agent-1", "TestBot")
	session.SetReadOnlyToolSurface(true)

	buildRequestToolsHook(context.Background(), session, reg, nil)([]string{"read_mail"})

	surface := map[string]bool{}
	for _, d := range session.SelectedToolDefs() {
		surface[d.Function.Name] = true
	}
	if !surface["search_mail"] || !surface["list_mail_folders"] {
		t.Fatalf("read companions are read-only and must load on a read-only surface; surface=%v", surface)
	}
}
