package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/selfknowledge"
)

// The orientation line must state the DOTTED path, the bare row key, and the section, because the
// join between them is what the model could not make on its own.
//
// The reference lists `vision_enabled` under `[multimodal]` and never writes the string
// `multimodal.vision_enabled` anywhere, so an answer required joining heading to row. Measured at
// temperature 0 against the live evidence, four of five refusing fields answered correctly once this
// line was present. Instructing the model to make the join is already in the system prompt with two
// worked examples and is not sufficient at 3B.
func TestWhereToLook_NamesTheDottedPathTheRowAndTheSection(t *testing.T) {
	got := whereToLook(selfknowledge.Field{TOMLPath: "multimodal.vision_enabled"})
	for _, want := range []string{"multimodal.vision_enabled", "`vision_enabled`", "`[multimodal]`"} {
		if !strings.Contains(got, want) {
			t.Errorf("orientation line is missing %s:\n%s", want, got)
		}
	}
}

// A nested path splits at the FIRST dot, because that is what the reference does: the row is
// `local_chat_host.gpu_layers` under `[models]`, not a bare `gpu_layers` under a
// `[models.local_chat_host]` section. Splitting at the LAST dot would name a heading that does not
// exist and a row key that is not how the reference spells it, sending the model looking for the
// wrong two things.
func TestWhereToLook_SplitsAtTheFirstSegment(t *testing.T) {
	got := whereToLook(selfknowledge.Field{TOMLPath: "models.local_chat_host.gpu_layers"})
	if !strings.Contains(got, "`local_chat_host.gpu_layers`") {
		t.Errorf("row key is not spelled as the reference spells it:\n%s", got)
	}
	if !strings.Contains(got, "`[models]`") {
		t.Errorf("section is not the first segment:\n%s", got)
	}
	if strings.Contains(got, "[models.local_chat_host]") {
		t.Errorf("names a section heading that does not exist in the reference:\n%s", got)
	}
}

// A single-segment path has no heading-to-row join to make, so it gets no line. Emitting one would
// tell the model to look for a row under a section that is really a top-level key.
func TestWhereToLook_SingleSegmentPathGetsNoLine(t *testing.T) {
	if got := whereToLook(selfknowledge.Field{TOMLPath: "providers_file"}); got != "" {
		t.Errorf("want no orientation line for a top-level key, got:\n%s", got)
	}
}
