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

// A small model sometimes parrots a request_tools RESULT as its final answer instead
// of taking the next step to call the hydrated tool (recorded: "Loaded: web_search.
// Call them directly now." and "Not in the catalog: rust-cli-tools." delivered to the
// user). IsRequestToolsPlumbing must recognize BOTH variants of Execute's actual output
// (drift-guarded here by running Execute) so finalizeContent never ships plumbing as an
// answer, and must NOT false-positive on a genuine reply.
func TestIsRequestToolsPlumbing_MatchesExecuteOutput(t *testing.T) {
	tool := &RequestToolsTool{}
	tctx := &Context{
		RequestTools: func(names []string) (loaded, unknown []string) {
			for _, n := range names {
				if n == "web_search" {
					loaded = append(loaded, n)
				} else {
					unknown = append(unknown, n)
				}
			}
			return loaded, unknown
		},
	}

	loadedRes, _ := tool.Execute(context.Background(), `{"names":["web_search"]}`, tctx)
	if !IsRequestToolsPlumbing(loadedRes.Output) {
		t.Errorf("the Loaded variant must be detected as plumbing: %q", loadedRes.Output)
	}
	unknownRes, _ := tool.Execute(context.Background(), `{"names":["rust-cli-tools"]}`, tctx)
	if !IsRequestToolsPlumbing(unknownRes.Output) {
		t.Errorf("the not-in-catalog variant must be detected as plumbing: %q", unknownRes.Output)
	}
	emptyRes, _ := tool.Execute(context.Background(), `{"names":[]}`, tctx)
	if !IsRequestToolsPlumbing(emptyRes.Output) {
		t.Errorf("the no-names variant must be detected as plumbing: %q", emptyRes.Output)
	}

	for _, answer := range []string{
		"The weather in Geneva is 20°C and clear.",
		"I loaded the report and it shows 3 open issues.", // contains "loaded" but not the plumbing marker
		"",
	} {
		if IsRequestToolsPlumbing(answer) {
			t.Errorf("a genuine answer must not be flagged as plumbing: %q", answer)
		}
	}
}
