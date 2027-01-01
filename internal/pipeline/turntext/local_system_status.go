package turntext

import "strings"

var localSystemStatusTargets = []string{
	"integration",
	"integrations",
	"channel",
	"channels",
	"connector",
	"connectors",
	"daemon",
	"roboticus",
	"config",
	"configuration",
	"plugin",
	"plugins",
	"sidecar",
	"provider",
	"providers",
	"subagent",
	"subagents",
	"mcp",
}

var localSystemStatusCues = []string{
	"health",
	"status",
	"check",
	"configured",
	"connected",
	"running",
	"state",
	"diagnostic",
	"diagnostics",
	"inspect",
	"list",
	"show",
	"verify",
}

// LooksLikeLocalSystemStatusTurn reports whether a lowercase prompt asks about
// roboticus's own local runtime/integration state (channels, integrations, health,
// config, providers, daemon) rather than live public web information (#237).
// Prompts containing an explicit external URL return false.
func LooksLikeLocalSystemStatusTurn(lower string) bool {
	if HasExplicitWebURL(lower) {
		return false
	}
	hasTarget := false
	for _, target := range localSystemStatusTargets {
		if containsWordToken(lower, target) {
			hasTarget = true
			break
		}
	}
	if !hasTarget {
		return false
	}
	for _, cue := range localSystemStatusCues {
		if containsWordToken(lower, cue) {
			return true
		}
	}
	return false
}

func containsWordToken(s, word string) bool {
	for i := 0; i < len(s); {
		idx := strings.Index(s[i:], word)
		if idx < 0 {
			return false
		}
		start := i + idx
		end := start + len(word)
		leftOK := start == 0 || !isASCIIAlphaNum(s[start-1])
		rightOK := end == len(s) || !isASCIIAlphaNum(s[end])
		if leftOK && rightOK {
			return true
		}
		i = start + 1
	}
	return false
}

func isASCIIAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}
