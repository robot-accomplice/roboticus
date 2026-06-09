package admin

import "testing"

func TestMechanicActionDisplayNameShortensLongLabels(t *testing.T) {
	if got := mechanicActionDisplayName("false_capability_denial_memories"); got != "capability_denials" {
		t.Fatalf("display name = %q", got)
	}
	if got := mechanicActionDisplayName(mechanicQuarantineRetentionAction); got != "quarantine_retention" {
		t.Fatalf("display name = %q", got)
	}
	if got := mechanicActionDisplayName("database_path"); got != "database_path" {
		t.Fatalf("display name = %q", got)
	}
}

func TestMechanicActionDisplayNamesFitColumn(t *testing.T) {
	names := []string{
		"config_file_loaded",
		"database_path",
		"false_capability_denial_memories",
		mechanicQuarantineRetentionAction,
		"derived_memory_hygiene",
		"sensitive_file_permissions",
		"gosh_scripting_engine",
	}
	for _, name := range names {
		display := mechanicActionDisplayName(name)
		if len(display) > mechanicActionNameWidth {
			t.Fatalf("%q display %q exceeds column width %d", name, display, mechanicActionNameWidth)
		}
	}
}
