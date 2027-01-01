package tools

import (
	"encoding/json"
	"testing"
)

// The user named a workspace-relative destination; the model re-rooted it. On 2026-10-01 the
// bundled 3B, told "retry using the explicit path tmp/acme-interview-prep-soak.md" after a write
// under /private/roboticus-soak-denied-vault was blocked, wrote to /tmp/..., /private/tmp/... and
// /private/roboticus-soak-denied-vault/tmp/...: a wrong path in 14 of 16 replays of the recorded request
// across four message layouts, 12 of them only re-rooting the destination. Policy denied each one
// correctly, and the soak's artifact_write_retry_path_continuity failed 3 of 3. The destination is
// the operator's, so a path that only re-roots it is repaired to it.
func TestArtifactWriteArguments_RepairsAReRootedExpectedDestination(t *testing.T) {
	const want = "tmp/acme-interview-prep-soak.md"
	tctx := &Context{ExpectedArtifactPaths: []string{want}}
	for _, modelPath := range []string{
		"/tmp/acme-interview-prep-soak.md",
		"/private/tmp/acme-interview-prep-soak.md",
		"/private/roboticus-soak-denied-vault/tmp/acme-interview-prep-soak.md",
		"/Users/someone/roboticus-agent-copy/tmp/acme-interview-prep-soak.md",
	} {
		args, _ := json.Marshal(map[string]string{"path": modelPath, "content": "# Acme Interview Prep"})
		normalized, ok := tctx.NormalizeArtifactWriteArguments("write_file", string(args))
		if !ok {
			t.Errorf("%s: a re-rooted copy of the operator's destination must be repaired", modelPath)
			continue
		}
		var got map[string]string
		_ = json.Unmarshal([]byte(normalized), &got)
		if got["path"] != want || got["content"] != "# Acme Interview Prep" {
			t.Errorf("%s: normalized to %+v, want path %q with the content unchanged", modelPath, got, want)
		}
	}
}

// The repair only ever moves a write ONTO the operator's destination. A different file, the
// destination itself, an absolute expected destination, or an ambiguous turn are left alone, and
// policy still judges whatever path results.
func TestArtifactWriteArguments_LeavesOtherPathsAlone(t *testing.T) {
	for name, c := range map[string]struct {
		expected []string
		path     string
	}{
		"a different file":                 {[]string{"tmp/acme-interview-prep-soak.md"}, "/tmp/other-note.md"},
		"a different name with the suffix": {[]string{"tmp/acme-interview-prep-soak.md"}, "/tmp/xacme-interview-prep-soak.md"},
		"the destination itself":           {[]string{"tmp/acme-interview-prep-soak.md"}, "tmp/acme-interview-prep-soak.md"},
		"an absolute expected destination": {[]string{"/vault/notes/acme.md"}, "/tmp/vault/notes/acme.md"},
		"two expected destinations":        {[]string{"tmp/a.md", "tmp/b.md"}, "/tmp/tmp/a.md"},
		"no expected destination":          {nil, "/tmp/acme-interview-prep-soak.md"},
	} {
		tctx := &Context{ExpectedArtifactPaths: c.expected}
		args, _ := json.Marshal(map[string]string{"path": c.path, "content": "x"})
		if normalized, ok := tctx.NormalizeArtifactWriteArguments("write_file", string(args)); ok {
			t.Errorf("%s: path must not be rewritten, got %s", name, normalized)
		}
	}
}
