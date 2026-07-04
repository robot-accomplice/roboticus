package core

// Packaged turnkey role presets (v1.4.0 RBAC). A preset is a NAMED role with a
// code-defined authority level and a starting tool policy, so an operator can grant a
// ready-made role (e.g. "assistant", "read-only") instead of hand-listing tools.
//
// SECURITY: like RoleToAuthority, a preset's AUTHORITY is defined HERE in code, never in
// config or the DB — a stored preset role can never silently escalate past the trust
// level the pipeline gates on. The tool policy is only a purely-restrictive STARTING
// point the operator can further tighten with `roboticus user role-policy`.

// RolePreset is a packaged role definition.
type RolePreset struct {
	Name        string
	Authority   AuthorityLevel
	Description string
	PolicyMode  string   // RoleToolPolicyDeny | RoleToolPolicyAllow
	PolicyTools []string // tools the mode applies to
}

// builtinRolePresets is the registry of packaged turnkey roles.
var builtinRolePresets = []RolePreset{
	{
		Name:        "assistant",
		Authority:   AuthorityPeer,
		Description: "Everyday assistant: full tool access except arbitrary shell.",
		PolicyMode:  RoleToolPolicyDeny,
		PolicyTools: []string{"bash"},
	},
	{
		Name:        "read-only",
		Authority:   AuthorityExternal,
		Description: "Look-up and read only: no tool that writes, sends, or executes.",
		PolicyMode:  RoleToolPolicyAllow,
		PolicyTools: []string{"recall_memory", "web_search", "http_fetch", "get_tool_list", "read_inbox"},
	},
	{
		Name:        "restricted",
		Authority:   AuthorityPeer,
		Description: "Peer without shell access or file writes.",
		PolicyMode:  RoleToolPolicyDeny,
		PolicyTools: []string{"bash", "write_file", "edit_file"},
	},
}

// RolePresetByName returns the preset with the given name, if it exists.
func RolePresetByName(name string) (RolePreset, bool) {
	for _, p := range builtinRolePresets {
		if p.Name == name {
			return p, true
		}
	}
	return RolePreset{}, false
}

// RolePresets returns a copy of all built-in presets (for listing).
func RolePresets() []RolePreset {
	out := make([]RolePreset, len(builtinRolePresets))
	copy(out, builtinRolePresets)
	return out
}

// ToolPolicy returns the preset's starting tool policy, keyed on its role name.
func (p RolePreset) ToolPolicy() RoleToolPolicy {
	return RoleToolPolicy{Role: p.Name, Mode: p.PolicyMode, Tools: p.PolicyTools}
}
