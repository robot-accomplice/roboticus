package artifacts

import "testing"

func TestClassifySourceArtifactRefs_AllowsInPlaceEditTargets(t *testing.T) {
	// Real failure case: "Go ahead and update your own OS.toml now. Read /path/OS.toml first, then update it..."
	// must NOT lock OS.toml as a read-only SourceInput.
	prompts := []string{
		"Go ahead and update your own OS.toml now. Read /Users/example/.roboticus/workspace/OS.toml first, then update it.",
		"Read config.yaml first, then edit it to add logging.",
		"Inspect README.md and update README.md with the new flags.",
	}
	for _, p := range prompts {
		got := classifySourceArtifactRefs(p, nil)
		if len(got) != 0 {
			t.Errorf("in-place edit prompt %q must not lock target as read-only SourceInput; got %v", p, got)
		}
	}

	// Negative control: reading one file to write a DIFFERENT file must still protect the source input.
	readOnlyPrompt := "Read notes.md and write a summary to report.md."
	got := classifySourceArtifactRefs(readOnlyPrompt, []ExpectedArtifactSpec{{Path: "report.md"}})
	if len(got) != 1 || got[0] != "notes.md" {
		t.Fatalf("read-only source input must remain protected; got %v", got)
	}
}
