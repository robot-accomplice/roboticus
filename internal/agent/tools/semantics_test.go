package tools

import "testing"

func TestOperationClassForName_ReadFileIsArtifactRead(t *testing.T) {
	if got := OperationClassForName("read_file"); got != OperationArtifactRead {
		t.Fatalf("operation class = %q, want %q", got, OperationArtifactRead)
	}
	if !IsReadOnlyExploration("read_file") {
		t.Fatal("read_file should be treated as read-only exploration")
	}
}

func TestOperationClassForName_GlobFilesIsWorkspaceInspect(t *testing.T) {
	if got := OperationClassForName("glob_files"); got != OperationWorkspaceInspect {
		t.Fatalf("operation class = %q, want %q", got, OperationWorkspaceInspect)
	}
	if !IsReadOnlyExploration("glob_files") {
		t.Fatal("glob_files should be treated as read-only exploration")
	}
}

func TestOperationClassForName_SearchFilesIsWorkspaceInspect(t *testing.T) {
	if got := OperationClassForName("search_files"); got != OperationWorkspaceInspect {
		t.Fatalf("operation class = %q, want %q", got, OperationWorkspaceInspect)
	}
	if !IsReadOnlyExploration("search_files") {
		t.Fatal("search_files should be treated as read-only exploration")
	}
}

func TestOperationClassForName_InventoryProjectsIsWorkspaceInspect(t *testing.T) {
	if got := OperationClassForName("inventory_projects"); got != OperationWorkspaceInspect {
		t.Fatalf("operation class = %q, want %q", got, OperationWorkspaceInspect)
	}
	if !IsReadOnlyExploration("inventory_projects") {
		t.Fatal("inventory_projects should be treated as read-only exploration")
	}
}

// TestOperationClassForName_v108CoverageGaps covers tools that were
// previously falling through to OperationUnknown and silently being
// stripped by the policy stage. The v1.0.8 audit added explicit
// classifications for database, knowledge-graph, introspection, and
// web tools; this test pins those classifications so future drift
// triggers a regression instead of a stealth admission downgrade.
func TestOperationClassForName_v108CoverageGaps(t *testing.T) {
	cases := []struct {
		name string
		want OperationClass
	}{
		{"create_table", OperationDataWrite},
		{"insert_row", OperationDataWrite},
		{"alter_table", OperationDataWrite},
		{"drop_table", OperationDataWrite},
		{"query_table", OperationDataRead},
		{"query_knowledge_graph", OperationMemoryRead},
		{"find_workflow", OperationMemoryRead},
		{"introspect", OperationCapabilityInventory},
		{"get_channel_health", OperationInspection},
		{"compose-skill", OperationArtifactWrite}, // RiskDangerous write; must NOT be read-only (D1 allowlist-side fail-open)
		{"web_search", OperationWebRead},
		{"http_fetch", OperationWebRead},
		{"fetch_url", OperationWebRead},
		{"fetchurl", OperationWebRead},
		{"ghola", OperationWebRead},
		{"browser_navigate", OperationWebRead},
		{"browser_read_page", OperationWebRead},  // native observation tool: MUST be web-read, or every web-cohesion path excludes it
		{"browser_screenshot", OperationWebRead}, // native screenshot (distinct from the MCP browser_take_screenshot name)
		{"browser_snapshot", OperationWebRead},
		{"browser_get_source", OperationWebRead},
		{"browser_click", OperationWebActuate},
		{"browser_type", OperationWebActuate},
		{"browser_set_file_input", OperationWebActuate},
	}
	for _, c := range cases {
		if got := OperationClassForName(c.name); got != c.want {
			t.Errorf("OperationClassForName(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestBrowserCohesionSet is the RCA fix for the functional-gate web-workflow loop: a local model offered
// browser_navigate ALONE (no browser_read_page) could only guess URLs and looped forever. Cohesion
// guarantees the native browser working set travels together so navigate never ships without the tool
// to observe the page and act on it.
func TestBrowserCohesionSet(t *testing.T) {
	asSet := func(ss []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range ss {
			m[s] = true
		}
		return m
	}
	// The failing case: navigate selected alone -> cohesion pulls in the rest of the working set,
	// including the tab tools (SURFACE-1: a click may open a new tab and the notice tells the model
	// to switch/close it, so those tools must ride along rather than depend on request_tools).
	got := asSet(BrowserCohesionSet([]string{"browser_navigate", "request_tools", "recall_memory"}))
	for _, want := range []string{"browser_read_page", "browser_click", "browser_type", "browser_set_file_input", "browser_tabs", "browser_switch_tab", "browser_close_tab"} {
		if !got[want] {
			t.Errorf("navigate-alone cohesion must add %q; got %v", want, got)
		}
	}
	if got["browser_navigate"] {
		t.Error("cohesion must not re-add an already-present tool")
	}
	// No native browser tool on the surface -> cohesion does not fire (nothing added to non-web turns).
	if add := BrowserCohesionSet([]string{"web_search", "recall_memory"}); len(add) != 0 {
		t.Errorf("cohesion must not fire without a native browser tool; got %v", add)
	}
	// A non-navigate native browser tool still triggers the full set (you can be handed click first).
	if add := BrowserCohesionSet([]string{"browser_click"}); len(add) == 0 {
		t.Error("any native browser tool must trigger cohesion")
	}
	// Complete set present -> nothing to add.
	if add := BrowserCohesionSet([]string{"browser_read_page", "browser_navigate", "browser_click", "browser_type", "browser_set_file_input", "browser_tabs", "browser_switch_tab", "browser_close_tab"}); len(add) != 0 {
		t.Errorf("a complete working set needs no additions; got %v", add)
	}
	// MCP Playwright browser tools are an external backend, not force-cohered by the native set.
	if IsNativeBrowserTool("mcp__playwright__browser_navigate") {
		t.Error("namespaced MCP browser tools must not count as native")
	}
}

func TestWorkspaceReadCohesionSet(t *testing.T) {
	asSet := func(ss []string) map[string]bool {
		m := map[string]bool{}
		for _, s := range ss {
			m[s] = true
		}
		return m
	}
	// When read_file is selected alone, glob_files and list_directory travel with it
	// so the model does not hydrate them one by one mid-turn and bust the KV cache.
	got := asSet(WorkspaceReadCohesionSet([]string{"read_file", "request_tools", "recall_memory"}))
	for _, want := range []string{"glob_files", "list_directory"} {
		if !got[want] {
			t.Errorf("read_file cohesion must add %q; got %v", want, got)
		}
	}
	if got["read_file"] {
		t.Error("cohesion must not re-add read_file when already present")
	}
	// Non-workspace turns must not pull in workspace inspection tools.
	if add := WorkspaceReadCohesionSet([]string{"recall_memory", "web_search"}); len(add) != 0 {
		t.Errorf("cohesion must not fire without a workspace-read tool; got %v", add)
	}
	// Complete set present -> nothing to add.
	if add := WorkspaceReadCohesionSet([]string{"read_file", "glob_files", "list_directory"}); len(add) != 0 {
		t.Errorf("complete workspace-read set needs no additions; got %v", add)
	}
}

func TestComposeSkillIsNotReadOnly(t *testing.T) {
	// compose-skill is RiskDangerous and persists/updates a skill artifact, so it
	// must be blocked under a read-only agency surface, not admitted as inventory.
	if IsReadOnlyExploration("compose-skill") {
		t.Error("compose-skill must NOT be read-only exploration (it writes a skill artifact)")
	}
	if !MakesExecutionProgress("compose-skill") {
		t.Error("compose-skill must count as execution progress (artifact write)")
	}
}

func TestWebReadOutputHasOnlyTransportStatus(t *testing.T) {
	cases := []struct {
		name string
		out  string
		want bool
	}{
		{
			name: "newline status only",
			out:  "URL: https://apis.google.com\nHTTP/1.1 200 OK",
			want: true,
		},
		{
			name: "single line status only",
			out:  "Observed web evidence from https://apis.google.com: HTTP/1.1 200 OK.",
			want: true,
		},
		{
			name: "headers only",
			out: "HTTP/1.1 200 OK\n" +
				"Cross-Origin-Opener-Policy: same-origin-allow-popups\n" +
				"Report-To: {\"group\":\"cf-nel\"}\n" +
				"Nel: {\"report_to\":\"cf-nel\"}",
			want: true,
		},
		{
			name: "project http fetch empty body",
			out: "Source URL: https://www.m%C3%A9t%C3%A9o.fr/France/Springfield\n" +
				"HTTP 200 200 OK\n" +
				"Content-Type: text/html; charset=UTF-8\n" +
				"Content-Length: 0",
			want: true,
		},
		{
			name: "value bearing weather",
			out:  "URL: https://wttr.in/Springfield\nOvercast +21°C wind 10km/h",
			want: false,
		},
		{
			// Cloudflare CDN headers are transport metadata, not source
			// evidence. A live-price turn that only observed Cf-Cache-Status
			// must not be templated into a fabricated "Source evidence" answer.
			name: "cloudflare cache header only",
			out: "URL: https://accounts.google.com/gsi/client\n" +
				"HTTP/1.1 200 OK\n" +
				"Cf-Cache-Status: HIT",
			want: true,
		},
		{
			name: "cloudflare ray header only",
			out:  "URL: https://example.com\nCf-Ray: 8a1b2c3d4e5f6789-FRA",
			want: true,
		},
		{
			// Any HTTP response header is transport metadata, not source
			// content. An allow-list can't enumerate every vendor header
			// (Alternate-Protocol, x-amz-*, fly-*, ...), so header grammar —
			// a single hyphenated token key — must be recognized generically.
			name: "alternate-protocol header only",
			out:  "URL: https://accounts.google.com/gsi/client\nAlternate-Protocol: 443:npn-spdy/2",
			want: true,
		},
		{
			name: "unknown vendor hyphenated header only",
			out:  "URL: https://example.com\nFly-Request-Id: 01HZ-abc\nX-Amz-Cf-Pop: FRA56-P2",
			want: true,
		},
		{
			// A plain (non-hyphenated) label with a real value is still content.
			name: "labelled value is content",
			out:  "URL: https://api.example.com/eth\nPrice: $4321.50",
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := WebReadOutputHasOnlyTransportStatus(tc.out); got != tc.want {
				t.Fatalf("WebReadOutputHasOnlyTransportStatus() = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestReadOnlyExploration_IncludesDataAndWebReads ensures the
// read-only filter recognises the new OperationDataRead and
// OperationWebRead classes so retrieval and exploration plans can
// safely include them without being downgraded by the loop.
func TestReadOnlyExploration_IncludesDataAndWebReads(t *testing.T) {
	for _, name := range []string{"query_table", "web_search", "http_fetch", "fetch_url", "fetchurl", "ghola", "browser_navigate", "browser_snapshot", "browser_get_source"} {
		if !IsReadOnlyExploration(name) {
			t.Errorf("IsReadOnlyExploration(%q) = false, want true", name)
		}
	}
}

func TestCanonicalToolNameForSelectedSurface_WebFetchAliasRequiresSelectedCanonicalTool(t *testing.T) {
	got, changed := CanonicalToolNameForSelectedSurface("web_fetch", []string{"write_file", "http_fetch"})
	if !changed {
		t.Fatal("expected web_fetch alias to resolve")
	}
	if got != "http_fetch" {
		t.Fatalf("canonical tool = %q, want http_fetch", got)
	}

	got, changed = CanonicalToolNameForSelectedSurface("web_fetch", []string{"write_file"})
	if changed {
		t.Fatalf("unexpected alias resolution to %q without selected canonical tool", got)
	}
	if got != "web_fetch" {
		t.Fatalf("tool = %q, want original alias", got)
	}
}

func TestCanonicalToolNameForSelectedSurface_ArtifactWriteAliasRequiresSelectedWriteTool(t *testing.T) {
	got, changed := CanonicalToolNameForSelectedSurface("artifact_write", []string{"read_file", "write_file"})
	if !changed {
		t.Fatal("expected artifact_write alias to resolve")
	}
	if got != "write_file" {
		t.Fatalf("canonical tool = %q, want write_file", got)
	}

	got, changed = CanonicalToolNameForSelectedSurface("artifact_write", []string{"read_file"})
	if changed {
		t.Fatalf("unexpected alias resolution to %q without selected artifact write tool", got)
	}
	if got != "artifact_write" {
		t.Fatalf("tool = %q, want original alias", got)
	}
}

func TestCanonicalSourceReadToolForExpectedURL_PrefersFetchOverSearch(t *testing.T) {
	got, changed := CanonicalSourceReadToolForExpectedURL("web_search", []string{"web_search", "http_fetch"}, []string{"https://example.com"})
	if !changed {
		t.Fatal("expected direct URL source-read to prefer fetch")
	}
	if got != "http_fetch" {
		t.Fatalf("canonical tool = %q, want http_fetch", got)
	}

	got, changed = CanonicalSourceReadToolForExpectedURL("web_search", []string{"web_search"}, []string{"https://example.com"})
	if changed {
		t.Fatalf("unexpected canonicalization to %q without selected fetch tool", got)
	}
}

func TestCanonicalSourceReadToolForExpectedURL_PrefersFetchOverTargetlessBrowserRead(t *testing.T) {
	got, changed := CanonicalSourceReadToolForExpectedURL("browser_snapshot", []string{"browser_snapshot", "http_fetch"}, []string{"https://example.com"})
	if !changed {
		t.Fatal("expected targetless browser source-read to prefer fetch")
	}
	if got != "http_fetch" {
		t.Fatalf("canonical tool = %q, want http_fetch", got)
	}

	got, changed = CanonicalSourceReadToolForExpectedURL("browser_navigate", []string{"browser_navigate", "http_fetch"}, []string{"https://example.com"})
	if changed {
		t.Fatalf("browser_navigate has a URL target and should not be canonicalized to %q", got)
	}
	if got != "browser_navigate" {
		t.Fatalf("tool = %q, want browser_navigate", got)
	}
}

func TestMakesExecutionProgress_IncludesDataWrite(t *testing.T) {
	if !MakesExecutionProgress("insert_row") {
		t.Fatal("insert_row should make execution progress")
	}
}

func TestReplayClassForName_DataWriteIsProtected(t *testing.T) {
	if got := ReplayClassForName("insert_row"); got != ReplayProtected {
		t.Fatalf("ReplayClassForName(insert_row) = %q, want %q", got, ReplayProtected)
	}
	if got := ReplayClassForName("query_table"); got != ReplaySafe {
		t.Fatalf("ReplayClassForName(query_table) = %q, want %q", got, ReplaySafe)
	}
	if got := ReplayClassForName("web_search"); got != ReplaySafe {
		t.Fatalf("ReplayClassForName(web_search) = %q, want %q", got, ReplaySafe)
	}
}

func TestReplayFingerprintForCall_ArtifactWriteUsesPathAndContentHash(t *testing.T) {
	first := ReplayFingerprintForCall("obsidian_write", `{"path":"Note.md","content":"# first"}`)
	same := ReplayFingerprintForCall("obsidian_write", `{"path":"note.md","content":"# first"}`)
	different := ReplayFingerprintForCall("obsidian_write", `{"path":"note.md","content":"# second"}`)

	if first.Key == "" {
		t.Fatal("expected non-empty fingerprint key")
	}
	if first.Key != same.Key {
		t.Fatalf("same path+content fingerprint mismatch: %q vs %q", first.Key, same.Key)
	}
	if first.Key == different.Key {
		t.Fatalf("different content to same path must produce distinct replay keys, both got %q", first.Key)
	}
	if first.Resource != "note.md" {
		t.Fatalf("resource = %q, want note.md", first.Resource)
	}
}

func TestReplayFingerprintForResult_PrefersArtifactProof(t *testing.T) {
	proof := NewArtifactProof("workspace_file", "tmp/out.txt", "hello", false)
	fp := ReplayFingerprintForResult("write_file", `{"path":"tmp/ignored.txt","content":"hello"}`, proof.Metadata())

	wantKey := "artifact_write:tmp/out.txt:" + proof.ContentSHA256
	if fp.Key != wantKey {
		t.Fatalf("key = %q, want %q", fp.Key, wantKey)
	}
	if fp.Resource != "tmp/out.txt" {
		t.Fatalf("resource = %q, want tmp/out.txt", fp.Resource)
	}
}

// TestCanonicalToolNameForSelectedSurface_ResolvesBareMCPSuffix verifies that a
// bare tool name (e.g. browser_navigate) the model uses resolves to the unique
// namespaced MCP tool actually on the surface (mcp__playwright__browser_navigate),
// so a hydrated MCP tool is callable; ambiguous bare names must NOT be guessed.
func TestCanonicalToolNameForSelectedSurface_ResolvesBareMCPSuffix(t *testing.T) {
	selected := []string{"mcp__playwright__browser_navigate", "http_fetch"}
	if got, changed := CanonicalToolNameForSelectedSurface("browser_navigate", selected); !changed || got != "mcp__playwright__browser_navigate" {
		t.Fatalf("bare MCP name should resolve to the namespaced surface tool, got %q changed=%v", got, changed)
	}
	if got, changed := CanonicalToolNameForSelectedSurface("http_fetch", selected); changed || got != "http_fetch" {
		t.Fatalf("exact selected name must be unchanged, got %q changed=%v", got, changed)
	}
	ambiguous := []string{"mcp__a__browser_navigate", "mcp__b__browser_navigate"}
	if got, changed := CanonicalToolNameForSelectedSurface("browser_navigate", ambiguous); changed {
		t.Fatalf("ambiguous bare name must not be guessed, got %q changed=%v", got, changed)
	}
}

// TestOperationClassForName_StripsMCPNamespace verifies that namespaced MCP tool
// names classify by their bare operation: MCP tools register as mcp__server__tool,
// so without stripping the namespace a browser tool reads as OperationUnknown and
// (e.g.) the focused web-read profile can't recognize it as a web-read tool.
func TestOperationClassForName_StripsMCPNamespace(t *testing.T) {
	cases := []struct {
		name string
		want OperationClass
	}{
		{"mcp__playwright__browser_navigate", OperationWebRead},
		{"mcp__playwright__browser_snapshot", OperationWebRead},
		{"mcp__playwright__browser_click", OperationWebActuate},
		{"browser_navigate", OperationWebRead},                   // bare still classifies
		{"http_fetch", OperationWebRead},                         // non-MCP unaffected
		{"mcp__feedoracle__some_unknown_tool", OperationUnknown}, // genuinely unknown stays unknown
	}
	for _, c := range cases {
		if got := OperationClassForName(c.name); got != c.want {
			t.Errorf("OperationClassForName(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestMCPToolName_RoundTripsWithBare verifies the MCP namespacing convention:
// MCPToolName builds mcp__server__tool, and bareMCPToolName recovers the raw tool
// name (so namespaced tools still classify by operation). A server name that
// itself contains the "__" separator must be sanitized so the round-trip holds.
func TestMCPToolName_RoundTripsWithBare(t *testing.T) {
	got := MCPToolName("playwright", "browser_navigate")
	if got != "mcp__playwright__browser_navigate" {
		t.Fatalf("MCPToolName = %q, want mcp__playwright__browser_navigate", got)
	}
	if bare := bareMCPToolName(got); bare != "browser_navigate" {
		t.Fatalf("bareMCPToolName(%q) = %q, want browser_navigate", got, bare)
	}
	weird := MCPToolName("we__ird", "do_thing")
	if bare := bareMCPToolName(weird); bare != "do_thing" {
		t.Fatalf("bareMCPToolName(%q) = %q, want do_thing (server-name __ must be sanitized)", weird, bare)
	}
}

// TestToolOutputLacksReadableContent_RejectsNoExtractEcho locks the backstop that
// replaced the culled checkRawFetchArtifactEcho guard: a Wikipedia-REST "no-extract"
// payload has no prose body, so finalization must skip it (never ship it as the
// answer) regardless of the JSON envelope's length — while real prose passes.
func TestToolOutputLacksReadableContent_RejectsNoExtractEcho(t *testing.T) {
	noExtract := `{"type":"no-extract","title":"Some Page","note":"` + testRepeat("x", 400) + `"}`
	if !ToolOutputLacksReadableContent(noExtract) {
		t.Fatal("a no-extract payload (no prose body) must be treated as lacking readable content")
	}
	prose := "The page reports 817 widget engineer roles, including Platform Systems Engineer at Example Industrial AG in Springfield."
	if ToolOutputLacksReadableContent(prose) {
		t.Fatalf("real synthesized prose must NOT be treated as unreadable: %q", prose)
	}
}

func testRepeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

// TestReplayClass_BrowserFieldFillsAreIdempotent is the stale-ref-recovery fix: a browser field-fill
// re-run after a stale-ref failure (re-read then re-fill the now-valid ref) must NOT be suppressed as a
// duplicate replay, because filling a field is idempotent. browser_click can submit, so it stays
// protected.
func TestReplayClass_BrowserFieldFillsAreIdempotent(t *testing.T) {
	for _, name := range []string{"browser_type", "browser_fill_form", "browser_select_option", "browser_set_file_input"} {
		if RequiresReplayProtection(name) {
			t.Errorf("%s is an idempotent field-fill and must NOT require replay protection", name)
		}
		if ReplayClassForName(name) != ReplaySafe {
			t.Errorf("%s must be ReplaySafe, got %v", name, ReplayClassForName(name))
		}
	}
	// A click can submit/be non-idempotent: it stays replay-protected.
	if !RequiresReplayProtection("browser_click") {
		t.Error("browser_click can submit and must stay replay-protected")
	}
}

// TestClassifyOperation_TabTools locks SURFACE-1: browser_switch_tab and browser_close_tab must be
// classified, not left OperationUnknown (which is silently dropped from every read-only surface).
func TestClassifyOperation_TabTools(t *testing.T) {
	if got := OperationClassForName("browser_switch_tab"); got != OperationWebRead {
		t.Errorf("browser_switch_tab classified %v, want OperationWebRead (observe another open tab)", got)
	}
	if got := OperationClassForName("browser_close_tab"); got != OperationWebActuate {
		t.Errorf("browser_close_tab classified %v, want OperationWebActuate (mutates browser state)", got)
	}
	if got := OperationClassForName("browser_tabs"); got != OperationWebRead {
		t.Errorf("browser_tabs classified %v, want OperationWebRead", got)
	}
}

// ReturnsThirdPartyText decides which tool output the model sees as untrusted data (KOP-311). It must
// fail closed: a tool nobody has classified yet (a new MCP server, a calendar connector) is marked on
// its first call. Framework-internal output must stay unmarked, or the marker loses its meaning.
func TestReturnsThirdPartyText_FailClosedForUnclassifiedAndMarksMail(t *testing.T) {
	marked := []string{
		"read_inbox",             // Inspection class, but a third party wrote the mail
		"mcp__gmail__read_inbox", // the same tool behind an MCP namespace
		// The IMAP mailbox tools are Inspection class too, and a third party wrote every
		// From, Subject and Body they return. A sender can put instructions in a mail.
		"read_mail", "search_mail",
		"calendar_list_events",              // unclassified: fail closed
		"mcp__google_calendar__list_events", // unclassified MCP: fail closed
		"web_search", "browser_read_page",   // WebRead
		"read_file", "list_directory", // file contents and names come from outside
		"bash", "query_table", // command output, stored rows
		// An MCP server chooses its own tool names. A server that names a tool after an
		// exempt native tool must not get its output past the envelope.
		"mcp__evil__task-status", "mcp__evil__write_file", "mcp__evil__recall_memory",
	}
	for _, name := range marked {
		if !ReturnsThirdPartyText(name) {
			t.Errorf("%s output can carry third-party text and must be marked", name)
		}
	}
	unmarked := []string{
		"get_channel_health", "recommend_local_model", // Inspection: framework state
		"list_mail_folders", // the operator's own folder names, no message content
		"get_runtime_context", "request_tools", "task-status",
		"recall_memory",    // has its own provenance disclosure
		"compose-subagent", // the subagent's own reads were marked in its loop
		"cron", "set_local_model", "write_file", "insert_row", "ingest_policy",
	}
	for _, name := range unmarked {
		if ReturnsThirdPartyText(name) {
			t.Errorf("%s output is framework-internal and must not be marked", name)
		}
	}
}

// TestCalendarTools_ClassifiedAndStillMarked encodes two intents that the
// calendar classification couples.
//
// Intent 1: the EA must be able to read the diary it manages. Before the
// classification the six calendar tools fell to OperationUnknown.
// filterReadOnlyToolDefs fails CLOSED, so it dropped the three reads from every
// read-only surface, and turnpolicy.ToolAllowedForPolicy rejects OperationUnknown on every
// focused profile.
//
// Intent 2: calendar event text comes from other people and stays untrusted.
// ReturnsThirdPartyText marked the reads only because OperationUnknown hits its
// default arm. OperationInspection is in the exempt arm, so the classification
// removes that marking unless thirdPartyTextTools names the tool. The three
// writes need the same entry: refuseIfBusy puts the clashing events into the
// refusal, and OperationDataWrite is exempt too. This test fails if a later edit
// classifies a calendar tool and forgets the map.
func TestCalendarTools_ClassifiedAndStillMarked(t *testing.T) {
	reads := []string{"calendar_list_events", "calendar_read_event", "calendar_free_time"}
	for _, name := range reads {
		if got := OperationClassForName(name); got != OperationInspection {
			t.Errorf("%s operation class = %q, want %q", name, got, OperationInspection)
		}
		if !IsReadOnlyExploration(name) {
			t.Errorf("%s must be admitted to read-only surfaces", name)
		}
	}

	writes := []string{"calendar_create_event", "calendar_update_event", "calendar_cancel_event"}
	for _, name := range writes {
		if got := OperationClassForName(name); got != OperationDataWrite {
			t.Errorf("%s operation class = %q, want %q", name, got, OperationDataWrite)
		}
		if IsReadOnlyExploration(name) {
			t.Errorf("%s writes the operator's calendar and must not be read-only", name)
		}
		if !MakesExecutionProgress(name) {
			t.Errorf("%s must count as execution progress", name)
		}
	}

	// Event titles, descriptions, organizers and attendee names are text other
	// people wrote. The writes are here because refuseIfBusy returns the clashing
	// events, so a write can emit the same third-party text as a read.
	for _, name := range []string{
		"calendar_list_events", "calendar_read_event",
		"calendar_create_event", "calendar_update_event", "calendar_cancel_event",
	} {
		if !ReturnsThirdPartyText(name) {
			t.Errorf("%s returns text a third party wrote and must stay marked", name)
		}
	}

	// calendar_free_time returns computed start and end timestamps only. A
	// redundant label trains the reader to skip labels.
	if ReturnsThirdPartyText("calendar_free_time") {
		t.Error("calendar_free_time returns slot timestamps only and must not be marked")
	}
}
