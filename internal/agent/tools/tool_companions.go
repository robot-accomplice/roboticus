package tools

import "strings"

// resolveToolNameBySuffix resolves a bare/short tool name to a single fully
// qualified candidate. MCP tools are registered namespaced (mcp__server__tool),
// but models routinely reference them by the bare suffix (e.g. browser_navigate).
// Returns the exact match when present, otherwise the unique candidate ending in
// "__<name>"; returns "" when there is no match or more than one (ambiguous —
// callers must never guess which server's tool the model meant).
func resolveToolNameBySuffix(name string, candidates []string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	suffix := "__" + name
	var match string
	n := 0
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == name {
			return c
		}
		if strings.HasSuffix(c, suffix) {
			match = c
			n++
		}
	}
	if n == 1 {
		return match
	}
	return ""
}

// mailReadFamily is the set of mail tools a find-then-open task needs together.
var mailReadFamily = []string{toolNameSearchMail, "read_mail", toolNameListMailFolders}

// toolCompanions maps a tool to the tools that request_tools loads with it (KOP-400).
// Only read tools are grouped: a read request must not widen the surface with a write.
var toolCompanions = map[string][]string{
	toolNameSearchMail:       mailReadFamily,
	"read_mail":         mailReadFamily,
	toolNameListMailFolders: mailReadFamily,
}

// ToolCompanions returns the tools to load together with name, other than name itself.
func ToolCompanions(name string) []string {
	var out []string
	for _, c := range toolCompanions[name] {
		if c != name {
			out = append(out, c)
		}
	}
	return out
}
