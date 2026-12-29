package tools

import (
	"strings"
	"testing"
)

// KOP-178 gate: declared large-output read/listing tools must implement SupersessionCompactor
// with key-scoped (or explicit global) supersession and idempotent compaction, while shell
// execution (bash) must explicitly NOT declare supersession.
func TestSupersessionCompactor_BuiltinContractGate(t *testing.T) {
	supersedable := []struct {
		tool     Tool
		sampleA  string
		sampleB  string
		sameKey  bool
		keepText bool
	}{
		{&BrowserReadPageTool{}, `{}`, `{}`, true, false},
		{&BrowserReadTextTool{}, `{}`, `{}`, true, false},
		{&ListDirectoryTool{}, `{"path":"src"}`, `{"path":"docs"}`, false, false},
		{&GlobFilesTool{}, `{"path":"src","pattern":"*.go"}`, `{"path":"src","pattern":"*.md"}`, false, false},
		{&ReadFileTool{}, `{"path":"a.go"}`, `{"path":"b.go"}`, false, false},
	}

	for _, tc := range supersedable {
		c, ok := tc.tool.(SupersessionCompactor)
		if !ok {
			t.Fatalf("tool %q must implement SupersessionCompactor", tc.tool.Name())
		}
		keyA, okA := c.SupersessionKey(tc.sampleA)
		keyB, okB := c.SupersessionKey(tc.sampleB)
		if !okA || keyA == "" || !okB || keyB == "" {
			t.Fatalf("tool %q returned invalid keys: (%q,%v) (%q,%v)", tc.tool.Name(), keyA, okA, keyB, okB)
		}
		if tc.sameKey && keyA != keyB {
			t.Fatalf("tool %q should supersede globally; keys differed: %q vs %q", tc.tool.Name(), keyA, keyB)
		}
		if !tc.sameKey && keyA == keyB {
			t.Fatalf("tool %q should scope supersession by arguments; keys collided: %q", tc.tool.Name(), keyA)
		}
		if tc.tool.Name() != "browser_read_page" {
			compacted, changed := c.CompactSuperseded("large output body", nil, false)
			if !changed || !strings.HasPrefix(compacted, supersededMarkerPrefix) {
				t.Fatalf("tool %q CompactSuperseded = (%q, %v), want superseded breadcrumb", tc.tool.Name(), compacted, changed)
			}
			// Idempotency: compacting an already-superseded breadcrumb must be a no-op.
			if _, changedAgain := c.CompactSuperseded(compacted, nil, false); changedAgain {
				t.Fatalf("tool %q CompactSuperseded must be idempotent", tc.tool.Name())
			}
		}
	}

	// Partial slice reads on read_file must NOT supersede each other.
	rf := &ReadFileTool{}
	if _, ok := rf.SupersessionKey(`{"path":"a.go","offset":100,"limit":50}`); ok {
		t.Fatal("read_file with offset/limit must not supersede other reads")
	}

	// Bash cannot be proven supersedable and must not implement SupersessionCompactor.
	var bashTool Tool = &BashTool{}
	if _, ok := bashTool.(SupersessionCompactor); ok {
		t.Fatal("bash must not declare SupersessionCompactor")
	}
}
