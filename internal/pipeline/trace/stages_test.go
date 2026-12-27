package trace

import "testing"

func TestStageRegistry_IntegrityAndLookups(t *testing.T) {
	stages := AllStages()
	if len(stages) == 0 {
		t.Fatal("stage registry must not be empty")
	}

	seenStage := make(map[Stage]bool, len(stages))
	seenDecimal := make(map[string]bool, len(stages))
	for _, spec := range stages {
		if spec.Stage == "" || spec.DecimalID == "" || spec.Label == "" {
			t.Fatalf("stage spec has empty field: %+v", spec)
		}
		if seenStage[spec.Stage] {
			t.Errorf("duplicate Stage constant %q in registry", spec.Stage)
		}
		seenStage[spec.Stage] = true

		if seenDecimal[spec.DecimalID] {
			t.Errorf("duplicate DecimalID %q in registry", spec.DecimalID)
		}
		seenDecimal[spec.DecimalID] = true

		if got, ok := LookupStage(spec.Stage); !ok || got.DecimalID != spec.DecimalID {
			t.Errorf("LookupStage(%q) = (%+v, %v), want DecimalID %q", spec.Stage, got, ok, spec.DecimalID)
		}
		if got, ok := LookupStageByDecimal(spec.DecimalID); !ok || got.Stage != spec.Stage {
			t.Errorf("LookupStageByDecimal(%q) = (%+v, %v), want Stage %q", spec.DecimalID, got, ok, spec.Stage)
		}
		if got := StageDecimalID(string(spec.Stage)); got != spec.DecimalID {
			t.Errorf("StageDecimalID(%q) = %q, want %q", spec.Stage, got, spec.DecimalID)
		}
	}

	if got := MajorStageCount(); got != 13 {
		t.Errorf("MajorStageCount() = %d, want 13", got)
	}
}

func TestTraceRecorder_BeginStageRecordsCanonicalSpanName(t *testing.T) {
	tr := NewTraceRecorder()
	tr.BeginStage(StageToolPruning)
	cs := tr.CurrentSpan()
	if cs.Name != string(StageToolPruning) {
		t.Fatalf("CurrentSpan().Name = %q, want %q", cs.Name, StageToolPruning)
	}
	if id := StageDecimalID(cs.Name); id != "11.6" {
		t.Fatalf("StageDecimalID(%q) = %q, want %q", cs.Name, id, "11.6")
	}
	tr.EndSpan("ok")
}
