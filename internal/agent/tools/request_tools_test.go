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
