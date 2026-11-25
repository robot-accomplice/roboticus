package pathargs

import (
	"encoding/json"
	"strings"
	"testing"
)

// IsPathShaped is the whole reason the path_protection rule can scan every argument value without
// denying routine writes. It must be PERMISSIVE about what a path looks like (a bare word is a
// valid relative path) and strict only about the two things no path has: length past PATH_MAX and
// a line break. If it ever rejected an ordinary path, a protected file would again be reachable.
func TestIsPathShaped(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  bool
	}{
		{"bare word is a relative path", "notes", true},
		{"relative path", "docs/setup.md", true},
		{"absolute path", "/etc/passwd", true},
		{"dotfile", ".env", true},
		{"path at the length bound", strings.Repeat("a", MaxValueLen), true},
		{"one byte past the bound is content", strings.Repeat("a", MaxValueLen+1), false},
		{"a line break means prose, not a path", "see .env\nfor the key", false},
		{"carriage return too", "a\r\nb", false},
		{"empty", "   ", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsPathShaped(tc.value); got != tc.want {
				t.Fatalf("IsPathShaped(%d bytes) = %v, want %v", len(tc.value), got, tc.want)
			}
		})
	}
}

// Candidates must reach a value at any depth and under any key. A tool that takes a list of edits
// hides its destinations inside an array, and a key list reading the top level would miss them.
func TestCandidatesReachesEveryDepth(t *testing.T) {
	got := Candidates(`{"a":"one","b":["two",{"c":"three"}],"d":{"e":{"f":"four"}}}`)
	want := map[string]bool{"one": true, "two": true, "three": true, "four": true}
	if len(got) != len(want) {
		t.Fatalf("got %d candidates %v, want %d", len(got), got, len(want))
	}
	for _, g := range got {
		if !want[g] {
			t.Fatalf("unexpected candidate %q", g)
		}
	}
}

// Malformed JSON must not silently yield nothing to inspect. A caller that cannot parse the
// arguments still has to scan them, so the raw text is the candidate.
func TestCandidatesFallsBackToRawTextWhenJSONIsInvalid(t *testing.T) {
	got := Candidates(`{"path": ".env"`)
	if len(got) != 1 || !strings.Contains(got[0], ".env") {
		t.Fatalf("malformed arguments produced %v, want the raw text", got)
	}
}

// First must answer in the order the list declares, because that order IS the tool's resolution
// order. If First disagreed with the tool, the policy rule and the tool would again act on
// different files (KOP-203).
func TestFirstFollowsAliasOrder(t *testing.T) {
	fields := jsonFields(t, `{"target_path":"second.txt","path":"first.txt"}`)
	key, value, ok := First(fields, FileAliases)
	if !ok || key != "path" || value != "first.txt" {
		t.Fatalf("First = (%q,%q,%v), want (path,first.txt,true)", key, value, ok)
	}
}

// An empty or whitespace value is not a destination. Without this, write_file {"path":"  ",
// "target_path":"x"} would resolve to the blank value and fail instead of writing x.
func TestFirstSkipsBlankValues(t *testing.T) {
	fields := jsonFields(t, `{"path":"   ","target_path":"real.txt"}`)
	key, value, ok := First(fields, FileAliases)
	if !ok || key != "target_path" || value != "real.txt" {
		t.Fatalf("First = (%q,%q,%v), want (target_path,real.txt,true)", key, value, ok)
	}
}

// IsRooted must accept a POSIX absolute path on every host. filepath.IsAbs alone rejects "/tmp/x"
// on Windows for lacking a drive letter, so a check written with it never fired there
// (Test (windows-latest), PR #471).
func TestIsRootedAcceptsPOSIXAbsolutePathOnEveryHost(t *testing.T) {
	if !IsRooted("/tmp/x") {
		t.Fatal(`IsRooted("/tmp/x") = false; the workspace_only check would not fire`)
	}
	if IsRooted("docs/setup.md") {
		t.Fatal("a relative path reported as rooted")
	}
}

// Under must clean both sides. A raw prefix match says "/abc" is under "/a", which would let a
// sibling directory pass the workspace_only allow list.
func TestUnderIsNotFooledByASharedPrefix(t *testing.T) {
	if Under("/abc/file", "/a") {
		t.Fatal(`Under("/abc/file","/a") = true; a sibling escaped the allow list`)
	}
	if !Under("/a/b/../c", "/a") {
		t.Fatal("a path inside the base was reported outside it")
	}
}

func jsonFields(t *testing.T, raw string) map[string]json.RawMessage {
	t.Helper()
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &fields); err != nil {
		t.Fatalf("test fixture is not valid JSON: %v", err)
	}
	return fields
}
