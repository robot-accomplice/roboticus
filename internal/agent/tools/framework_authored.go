package tools

import "strings"

// ResultIsFrameworkAuthored reports whether a tool's result text comes only from the framework:
// ids, paths, counts and status lines that no third party can write. It is the fail-closed twin
// of ReturnsThirdPartyText. ReturnsThirdPartyText decides which results get an untrusted label,
// so it errs toward fewer labels. This function decides whether a result may sit under an
// approval that no person saw, so it errs the other way: a class is listed here only when its
// output is framework text, and every other class, every MCP tool and every unknown name
// returns false.
func ResultIsFrameworkAuthored(name string) bool {
	lower := strings.TrimSpace(strings.ToLower(name))
	if strings.HasPrefix(lower, "mcp__") {
		return false
	}
	switch OperationClassForName(lower) {
	case OperationRuntimeContextRead,
		OperationConfigWrite,
		OperationAuthorityWrite,
		OperationArtifactWrite,
		OperationDataWrite:
		return true
	default:
		return false
	}
}
