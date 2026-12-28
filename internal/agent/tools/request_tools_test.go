package tools

import (
	"context"
	"strings"
	"testing"
)

func TestRequestToolsTool_HydratesKnownAndReportsUnknown(t *testing.T) {
	var loadedArg []string
	tctx := &Context{
		RequestTools: func(names []string) (loaded, unknown []string) {
			loadedArg = names
			for _, n := range names {
				if n == "calendar_read" {
					loaded = append(loaded, n)
				} else {
					unknown = append(unknown, n)
				}
			}
			return loaded, unknown
		},
	}
	tool := &RequestToolsTool{}
	res, err := tool.Execute(context.Background(), `{"names":["calendar_read","bogus_tool"]}`, tctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(loadedArg) != 2 {
		t.Fatalf("hook should receive both names, got %v", loadedArg)
	}
	if !strings.Contains(res.Output, "calendar_read") {
		t.Fatalf("output should confirm the loaded tool, got %q", res.Output)
	}
	if !strings.Contains(res.Output, "bogus_tool") {
		t.Fatalf("output should report the unknown name, got %q", res.Output)
	}
}

func TestRequestToolsTool_NoHookIsGracefulNotPanic(t *testing.T) {
	tool := &RequestToolsTool{}
	if _, err := tool.Execute(context.Background(), `{"names":["x"]}`, &Context{}); err != nil {
		t.Fatalf("missing hook must degrade gracefully, got error: %v", err)
	}
}

// A wrong request_tools guess must self-correct in ONE step. The KOP-93 (#326) baseline-primary soak
// RCA (2026-08-07) showed the model guessing non-existent tool names ("web-interaction-method"),
// getting a bare "Not in the catalog" rejection, and re-guessing -- a tool-discovery loop that on
// a slow local model burns a 150-350s round-trip per guess and blows the liveness budget. The tool
// now returns the closest REAL catalog names inline so the model picks the right one on its next
// step instead of looping.
func TestRequestToolsTool_UnknownNameSuggestsClosestCatalogNames(t *testing.T) {
	tctx := &Context{
		RequestTools: func(names []string) (loaded, unknown []string) {
			return nil, names // every name unknown
		},
		// The embedder-ranked hook: the web tools are nearest in meaning.
		ListTools: func(query string) ([]ToolCatalogEntry, bool) {
			if query != "web-interaction-method" {
				t.Fatalf("the unknown guess must be the ranking query; got %q", query)
			}
			return []ToolCatalogEntry{
				{Name: "http_fetch", Description: "Fetch content from a web URL over HTTP"},
				{Name: "web_search", Description: "Search the web for a query"},
			}, true
		},
	}
	res, err := (&RequestToolsTool{}).Execute(context.Background(), `{"names":["web-interaction-method"]}`, tctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(res.Output, "Not in the catalog: web-interaction-method") {
		t.Fatalf("must still report the unknown name, got %q", res.Output)
	}
	if !strings.Contains(res.Output, "Did you mean") {
		t.Fatalf("must suggest closest real names to break the guess loop, got %q", res.Output)
	}
	if !strings.Contains(res.Output, "http_fetch") && !strings.Contains(res.Output, "web_search") {
		t.Fatalf("must suggest a real web tool for a web-ish guess, got %q", res.Output)
	}
	if strings.Contains(res.Output, "read_file") {
		t.Fatalf("must not suggest an unrelated tool, got %q", res.Output)
	}
}

// When the embedder cannot rank, don't offer names chosen by shared words -- point at
// get_tool_list (the full catalog), still in this same turn's result.
func TestRequestToolsTool_UnknownWithNoCloseMatchFallsBackToCatalog(t *testing.T) {
	tctx := &Context{
		RequestTools: func(names []string) (loaded, unknown []string) { return nil, names },
		// The embedder abstained: no ranking, so no names chosen by shared words.
		ListTools: func(string) ([]ToolCatalogEntry, bool) {
			return []ToolCatalogEntry{{Name: "read_file", Description: "Read a local file from disk"}}, false
		},
	}
	res, err := (&RequestToolsTool{}).Execute(context.Background(), `{"names":["zzz_nonsense_qqq"]}`, tctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(res.Output, "Did you mean") {
		t.Fatalf("must not fabricate a suggestion with no real match, got %q", res.Output)
	}
	if !strings.Contains(res.Output, "get_tool_list") {
		t.Fatalf("must point at the full catalog when it cannot suggest, got %q", res.Output)
	}
}

func TestRequestToolsTool_CoHydratesWorkspaceReadWorkingSet(t *testing.T) {
	registered := map[string]bool{
		"list_directory": true,
		"read_file":      true,
		"glob_files":     true,
	}
	hydrated := map[string]bool{}
	tctx := &Context{
		RequestTools: func(names []string) (loaded, unknown []string) {
			for _, n := range names {
				if registered[n] && !hydrated[n] {
					hydrated[n] = true
					loaded = append(loaded, n)
				} else if !registered[n] {
					unknown = append(unknown, n)
				}
			}
			return loaded, unknown
		},
	}
	res, err := (&RequestToolsTool{}).Execute(context.Background(), `{"names":["list_directory"]}`, tctx)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	for _, want := range []string{"list_directory", "read_file", "glob_files"} {
		if !hydrated[want] {
			t.Errorf("co-hydration must hydrate %q alongside list_directory", want)
		}
		if !strings.Contains(res.Output, want) {
			t.Errorf("output must report %q as hydrated, got %q", want, res.Output)
		}
	}
	if strings.Contains(res.Output, "Not in the catalog") {
		t.Errorf("must not report unknown tools for clean co-hydration, got %q", res.Output)
	}
}
