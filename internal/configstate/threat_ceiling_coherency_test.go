package configstate

import (
	"reflect"
	"testing"

	"roboticus/internal/core"
)

// TestKnownEnums_ThreatCeilingMatchesCoreSource is the coherency guard: the
// UI/API config schema enum for security.threat_caution_ceiling MUST equal the
// core single source of settable values. If they drift, the UI can offer a
// value core's validator rejects forever -- the exact brick this fixes (UI
// offered low/medium/high/critical; core accepted authority names). This test
// makes that drift impossible to ship.
func TestKnownEnums_ThreatCeilingMatchesCoreSource(t *testing.T) {
	got := knownEnums["security.threat_caution_ceiling"]
	want := core.ValidThreatCautionCeilings()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UI enum for security.threat_caution_ceiling must equal core.ValidThreatCautionCeilings();\n got=%v\nwant=%v", got, want)
	}
}
