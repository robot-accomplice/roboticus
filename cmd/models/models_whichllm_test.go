package models

import (
	"reflect"
	"testing"
)

// whichllmArgs must always budget a positive --vram and append operator passthrough flags in order.
func TestWhichllmArgs(t *testing.T) {
	if got := whichllmArgs(24, nil); !reflect.DeepEqual(got, []string{"whichllm@latest", "--vram", "24"}) {
		t.Fatalf("base args = %v", got)
	}
	// Passthrough flags follow the budget.
	got := whichllmArgs(57, []string{"--fit", "gpu", "--context-length", "32768"})
	want := []string{"whichllm@latest", "--vram", "57", "--fit", "gpu", "--context-length", "32768"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("passthrough args = %v, want %v", got, want)
	}
	// A non-positive budget is clamped to 1 so whichllm always gets a valid VRAM figure.
	if got := whichllmArgs(0, nil); got[2] != "1" {
		t.Fatalf("zero budget must clamp to 1, got %v", got)
	}
}
