package policy

import (
	"testing"

	"roboticus/internal/agent/tools"
)

func TestValidationRule_AllowsShellScriptContentInWriteFile(t *testing.T) {
	rule := &validationRule{maxParamBytes: 64 * 1024}
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"./disk_check.sh","content":"#!/bin/bash\nused=$(df -P / | awk 'NR==2{print $5}')\nthresh=${1:-90}\n"}`,
	}
	res := rule.Evaluate(req, &tools.Registry{})
	if res.Denied() {
		t.Fatalf("write_file with bash script content must be allowed, got denied (%s: %s)", res.Rule, res.Reason)
	}
}

func TestValidationRule_StillDeniesPathTraversalOnWriteFilePath(t *testing.T) {
	rule := &validationRule{maxParamBytes: 64 * 1024}
	req := &ToolCallRequest{
		ToolName:  "write_file",
		Arguments: `{"path":"../../etc/passwd","content":"harmless"}`,
	}
	res := rule.Evaluate(req, &tools.Registry{})
	if res.Allowed {
		t.Fatal("negative control failed: write_file path traversal must still be denied")
	}
}
