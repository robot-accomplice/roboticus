package security

import (
	"strings"

	"github.com/rs/zerolog/log"
)

// childEnvAllowlist is what a bash, script or MCP child inherits from the daemon by default.
// Every other name is dropped: ROBOTICUS_MASTER_KEY decrypts the keystore, and provider API keys are
// credentials, so a child that copies the whole parent environment can print them (KOP-313).
var childEnvAllowlist = []string{"PATH", "HOME", "USER", "LANG", "TERM", "SHELL", "TMPDIR"}

// roboticusEnvPrefix marks the daemon's own variables. None of them pass to a child, not even when
// the operator lists one: ROBOTICUS_MASTER_KEY must never leave the daemon.
const roboticusEnvPrefix = "ROBOTICUS_"

// ChildEnv builds a child environment from parent: the allowlist, plus each name in passthrough
// that parent sets. A passthrough name passes even when it looks like a secret (GITHUB_TOKEN):
// listing it is the operator's explicit opt-in (decision 2026-12-01). Each passed name is logged
// so an audit can see which variables left; the value is never logged.
func ChildEnv(parent, passthrough []string) []string {
	values := map[string]string{}
	var order []string
	for _, kv := range parent {
		name, value, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, seen := values[name]; !seen {
			order = append(order, name)
		}
		values[name] = value // the last value wins, as in exec
	}

	allowed := map[string]bool{}
	for _, name := range childEnvAllowlist {
		allowed[name] = true
	}
	for _, name := range passthrough {
		if strings.HasPrefix(name, roboticusEnvPrefix) {
			log.Warn().Str("name", name).Msg("child env: passthrough refused, ROBOTICUS_ variables never pass to a child")
			continue
		}
		if _, set := values[name]; set && !allowed[name] {
			allowed[name] = true
			log.Info().Str("name", name).Msg("child env: passthrough variable passed to a child")
		}
	}

	env := []string{}
	for _, name := range order {
		if allowed[name] {
			env = append(env, name+"="+values[name])
		}
	}
	return env
}
