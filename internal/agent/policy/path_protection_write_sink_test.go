package policy

import (
	"strings"
	"testing"

	"roboticus/internal/agent/tools"
	"roboticus/internal/core"
	"roboticus/internal/pathargs"
)

// writeSinkRegistry registers the two builtin write sinks, as the daemon does. The rules learn
// that a tool is a sink from this registration, never from its name.
func writeSinkRegistry() *tools.Registry {
	reg := tools.NewRegistry()
	reg.Register(&tools.WriteFileTool{})
	reg.Register(&tools.EditFileTool{})
	return reg
}

// writeSinkNames are the tools whose destination KOP-203 reached unchecked.
var writeSinkNames = []string{"write_file", "edit_file"}

// KOP-203: a protected file must be denied through EVERY argument name the sink resolves its
// destination from. The alias list is read from pathargs.FileAliases, the list the sink itself
// uses, so a new alias is covered by this test the day it is added. A hard-coded copy here would
// be the same defect the issue reports: two lists that disagree.
//
// roboticus.toml is the product's config file name after the Roboticus rebrand (roboticus.toml in the
// issue text).
func TestPathProtection_WriteSinkAliasDeniesEveryProtectedPattern(t *testing.T) {
	rule := &pathProtectionRule{}
	reg := writeSinkRegistry()
	patterns := []string{".env", ".ssh/id_ed25519", "wallet.json", "roboticus.toml", "config-overrides.toml"}
	for _, toolName := range writeSinkNames {
		for _, alias := range pathargs.FileAliases {
			for _, target := range patterns {
				t.Run(toolName+"/"+alias+"/"+target, func(t *testing.T) {
					args := `{"` + alias + `":"` + target + `","content":"x","old_text":"a","new_text":"b"}`
					got := rule.Evaluate(&ToolCallRequest{ToolName: toolName, Arguments: args}, reg)
					if got.Allowed || got.Rule != "path_protection" {
						t.Fatalf("%s %s=%s: got %+v, want a path_protection denial", toolName, alias, target, got)
					}
				})
			}
		}
	}
}

// A sink call that names no destination must be DENIED. Before the fix the rule found no
// candidates and allowed the call, so it skipped the protected-pattern, traversal and
// workspace_only checks and left no audit row. The sink then failed on its own, which is not a
// policy decision. Fail closed: a decision without the target is a deny.
func TestPathProtection_WriteSinkWithoutDestinationIsDenied(t *testing.T) {
	rule := &pathProtectionRule{}
	reg := writeSinkRegistry()
	cases := map[string]string{
		"no destination argument":     `{"content":"x"}`,
		"blank destination":           `{"path":"   ","content":"x"}`,
		"unknown argument name only":  `{"destination":"notes.md","content":"x"}`,
		"destination is not a string": `{"path":42,"content":"x"}`,
		"arguments are not JSON":      `path=.env`,
	}
	for _, toolName := range writeSinkNames {
		for name, args := range cases {
			t.Run(toolName+"/"+name, func(t *testing.T) {
				got := rule.Evaluate(&ToolCallRequest{ToolName: toolName, Arguments: args}, reg)
				if got.Allowed || got.Rule != "path_protection" {
					t.Fatalf("%s %s: got %+v, want a path_protection denial", toolName, args, got)
				}
			})
		}
	}
}

// The deny for a missing destination belongs to declared sinks only. A tool that does not write a
// file has no destination to require, and denying it would break every argument-less tool.
func TestPathProtection_NonSinkWithoutPathIsAllowed(t *testing.T) {
	rule := &pathProtectionRule{}
	reg := writeSinkRegistry()
	reg.Register(&tools.ListDirectoryTool{})
	for _, toolName := range []string{"list_directory", "not_registered"} {
		got := rule.Evaluate(&ToolCallRequest{ToolName: toolName, Arguments: `{"limit":5}`}, reg)
		if !got.Allowed {
			t.Fatalf("%s with no path was denied: %+v", toolName, got)
		}
	}
}

// The shape filter drops a value with a line break or past pathargs.MaxValueLen, because such a
// value is content, not a path. A sink still writes it: "a\n/../.env" cleans to .env. So a sink's
// own destination is inspected whatever its shape.
func TestPathProtection_WriteSinkDestinationInspectedWhateverItsShape(t *testing.T) {
	rule := &pathProtectionRule{}
	reg := writeSinkRegistry()
	cases := map[string]string{
		"line break":       `{"path":"a\n/../.env","content":"x"}`,
		"past the length":  `{"path":"` + strings.Repeat("a/", pathargs.MaxValueLen) + `.env","content":"x"}`,
		"traversal hidden": `{"target_path":"a\n/../../outside.txt","content":"x"}`,
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			got := rule.Evaluate(&ToolCallRequest{ToolName: "write_file", Arguments: args}, reg)
			if got.Allowed {
				t.Fatalf("sink destination that is not path-shaped was allowed: %+v", got)
			}
		})
	}
}

// A routine write through any alias must still be allowed. Without this, a rule that denied every
// sink call would pass every test above.
func TestPathProtection_WriteSinkOrdinaryWriteAllowed(t *testing.T) {
	rule := &pathProtectionRule{}
	reg := writeSinkRegistry()
	for _, toolName := range writeSinkNames {
		for _, alias := range pathargs.FileAliases {
			args := `{"` + alias + `":"docs/notes.md","content":"x","old_text":"a","new_text":"b"}`
			if got := rule.Evaluate(&ToolCallRequest{ToolName: toolName, Arguments: args}, reg); !got.Allowed {
				t.Fatalf("%s %s=docs/notes.md denied: %+v", toolName, alias, got)
			}
		}
	}
}

// KOP-203: config_protection listed write_file by name and omitted edit_file, so edit_file could
// put a secret field into a config file. The rule now reads the FileWriteSink declaration, so
// both sinks are covered by the same check.
func TestConfigProtection_CoversEveryDeclaredWriteSink(t *testing.T) {
	rule := &configProtectionRule{}
	reg := writeSinkRegistry()
	args := `{"target_path":"roboticus.toml","old_text":"x","new_text":"api_key = \"secret\"","content":"api_key = \"secret\""}`
	for _, toolName := range writeSinkNames {
		got := rule.Evaluate(&ToolCallRequest{ToolName: toolName, Arguments: args, Authority: core.AuthorityOperator}, reg)
		if got.Allowed || got.Rule != "config_protection" {
			t.Fatalf("%s writing api_key into roboticus.toml: got %+v, want a config_protection denial", toolName, got)
		}
	}
}
