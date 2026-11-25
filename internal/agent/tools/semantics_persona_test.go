package tools

import (
	"strings"
	"testing"
)

// WHY (KOP-419): the loop refuses a model-initiated widen on a frozen surface that does
// not carry request_tools, and a frozen surface is built from persona GROUPS alone. If no
// group supplies request_tools, no OS.toml can ever produce a widenable frozen persona,
// and what the code documents as an operator switch is a fixed policy.
//
// This test is the proof that the switch is reachable from configuration. It fails if the
// tool_discovery group is removed or renamed, or if request_tools leaves it.
func TestPersonaToolNames_ToolDiscoveryGroupSuppliesTheWidenSwitch(t *testing.T) {
	names, unknown := PersonaToolNames([]string{"communications", "tool_discovery"})
	if len(unknown) != 0 {
		t.Fatalf("tool_discovery must be a known group name; unknown = %v", unknown)
	}
	if !hasToolName(names, RequestToolsName) {
		t.Fatalf("the tool_discovery group must supply %q: %v", RequestToolsName, names)
	}
	// Rank 5 puts it last. A persona that omits the group must render the same bytes it
	// rendered before the group existed, so the group may not displace any other tool.
	if names[len(names)-1] != RequestToolsName {
		t.Errorf("%q must sort last so it displaces no existing tool: %v", RequestToolsName, names)
	}
}

// WHY: the switch must be OFF by default. A persona that names only assistant groups gets
// a SEALED surface, which is the whole point of the freeze.
func TestPersonaToolNames_AssistantGroupsAloneDoNotSupplyTheWidenSwitch(t *testing.T) {
	names, _ := PersonaToolNames([]string{"communications", "lookups", "booking", "scheduling"})
	if hasToolName(names, RequestToolsName) {
		t.Fatalf("the assistant groups must not supply %q; the surface would never seal: %v",
			RequestToolsName, strings.Join(names, ","))
	}
}

func hasToolName(haystack []string, needle string) bool {
	for _, h := range haystack {
		if h == needle {
			return true
		}
	}
	return false
}
