package policy

import (
	"testing"

	"roboticus/internal/agent/tools"
)

func TestPathProtection_FirmwareIsReadOnlyWhileOSIsWritable(t *testing.T) {
	rule := &pathProtectionRule{}
	reg := tools.NewRegistry()

	// Agent MAY read FIRMWARE.toml to inspect its own guardrails.
	if res := rule.Evaluate(&ToolCallRequest{
		ToolName:  "read_file",
		Arguments: `{"path":"FIRMWARE.toml"}`,
	}, reg); res.Denied() {
		t.Fatalf("read_file on FIRMWARE.toml must be allowed, got denied: %s", res.Reason)
	}

	// Agent MUST NOT write, edit, or shell-modify FIRMWARE.toml (operator-only).
	for _, tc := range []struct {
		tool string
		args string
	}{
		{"write_file", `{"path":"FIRMWARE.toml","content":"rules = []"}`},
		{"edit_file", `{"path":"/Users/example/.roboticus/workspace/FIRMWARE.toml","old_text":"must","new_text":"optional"}`},
		{"bash", `{"command":"echo '' > FIRMWARE.toml"}`},
	} {
		if res := rule.Evaluate(&ToolCallRequest{ToolName: tc.tool, Arguments: tc.args}, reg); !res.Denied() {
			t.Errorf("%s on FIRMWARE.toml must be denied (operator-only)", tc.tool)
		}
	}

	// Direct artifact write stage shares CheckProtectedPath and must also deny FIRMWARE.toml.
	if res := CheckProtectedPath("FIRMWARE.toml"); !res.Denied() {
		t.Errorf("CheckProtectedPath(FIRMWARE.toml) must deny direct writes")
	}

	// Agent MAY freely write and edit OS.toml.
	for _, tool := range []string{"write_file", "edit_file"} {
		if res := rule.Evaluate(&ToolCallRequest{
			ToolName:  tool,
			Arguments: `{"path":"OS.toml","content":"[identity]\nname = \"Duncan\"\n"}`,
		}, reg); res.Denied() {
			t.Errorf("%s on OS.toml must be allowed, got denied: %s", tool, res.Reason)
		}
	}
	if res := CheckProtectedPath("OS.toml"); res.Denied() {
		t.Errorf("CheckProtectedPath(OS.toml) must allow agent writes, got denied: %s", res.Reason)
	}
}
