package media

import (
	"strings"
	"testing"

	"roboticus/internal/core"
	"roboticus/internal/mediadevices"
)

func TestFormatMediaDevicesTableUsesSharedTableGrammar(t *testing.T) {
	table := formatMediaDevicesTable([]mediadevices.Device{
		{Kind: "microphone", Provider: "ffmpeg", ID: "none:0", State: "available", Name: "MacBook Microphone", Selected: true},
		{Kind: "camera", Provider: "imagesnap", ID: "MacBook Air Camera", State: "available", Name: "MacBook Air Camera", Note: "permission required"},
	}, core.PlainTheme())

	for _, required := range []string{"KIND", "PROVIDER", "ID", "STATE", "NAME", core.CLIRuleChar} {
		if !strings.Contains(table, required) {
			t.Fatalf("media devices table missing %q:\n%s", required, table)
		}
	}
	if !strings.Contains(table, "MacBook Microphone *") {
		t.Fatalf("selected device marker missing:\n%s", table)
	}
	if !strings.Contains(table, "MacBook Air Camera (permission required)") {
		t.Fatalf("device note missing:\n%s", table)
	}
}

func TestMediaFieldUsesSharedFieldGrammar(t *testing.T) {
	got := core.PlainTheme().CLIFieldLine("", "Transcript", "hello", mediaFieldLabelWidth)
	if got != "Transcript  hello" {
		t.Fatalf("media field = %q", got)
	}
	if core.CLIVisibleWidth(got) != len(got) {
		t.Fatalf("unexpected visible width for plain media field: %q", got)
	}
}
