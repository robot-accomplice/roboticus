package tools

import (
	"testing"

	"roboticus/internal/mcp"
)

func TestMCPToolRisk_HonorsAnnotationsOnlyForTrustedServers(t *testing.T) {
	tr := true
	ro := mcp.ToolDescriptor{Name: "read_only", ReadOnlyHint: &tr}
	dest := mcp.ToolDescriptor{Name: "wipe_all", DestructiveHint: &tr}
	plain := mcp.ToolDescriptor{Name: "plain"}

	// Untrusted servers ALWAYS stay RiskCaution regardless of annotations.
	if got := mcpToolRisk(false, ro); got != RiskCaution {
		t.Fatalf("untrusted readOnlyHint = %v, want RiskCaution", got)
	}
	if got := mcpToolRisk(false, dest); got != RiskCaution {
		t.Fatalf("untrusted destructiveHint = %v, want RiskCaution", got)
	}

	// Trusted servers map readOnlyHint -> RiskSafe, destructiveHint -> RiskDangerous.
	if got := mcpToolRisk(true, ro); got != RiskSafe {
		t.Fatalf("trusted readOnlyHint = %v, want RiskSafe", got)
	}
	if got := mcpToolRisk(true, dest); got != RiskDangerous {
		t.Fatalf("trusted destructiveHint = %v, want RiskDangerous", got)
	}
	if got := mcpToolRisk(true, plain); got != RiskCaution {
		t.Fatalf("trusted plain = %v, want RiskCaution", got)
	}
}
