package memory

import "testing"

// TestInventoryProjectsIsDerivable pins the memory-grounding RCA: the
// inventory_projects tool produces an ephemeral filesystem scan
// ({root, project_count, projects}). Persisting it as episodic memory pollutes
// fact recall — its "project" tokens match queries like "project codename" and
// the agent grounds on the scan instead of the real fact (a confabulation). Like
// list_directory/read_file, its output must be treated as derivable and skipped.
func TestInventoryProjectsIsDerivable(t *testing.T) {
	if !derivableTools["inventory_projects"] {
		t.Fatal("inventory_projects must be derivable (ephemeral scan), or its output pollutes fact recall")
	}
}

// TestRecallMemoryIsDerivable pins that recall results are not persisted as
// memories. A stored "recall_memory: Found N memories matching ..." tool_event
// was observed in recall output, matching later fact queries — recursive recall
// noise. recall_memory output is ephemeral and must be skipped.
func TestRecallMemoryIsDerivable(t *testing.T) {
	if !derivableTools["recall_memory"] {
		t.Fatal("recall_memory must be derivable, or recall results recurse into memory as noise")
	}
}
