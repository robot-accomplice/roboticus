// Code organization: part of package daemon, split from daemon_phases_tools.go. This file wires
// the Slack agent tools to one Slack Web API client that uses the token of the configured mode.
package daemon

import (
	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/channel"
	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/slackapi"
)

// registerSlackTools registers the Slack read and write tools for the configured mode. The token is the
// keystore entry of that mode only: there is no fallback to the other mode's token. When the
// token is missing, no Slack tool is registered; registerSlack has already raised the boot
// advisory for the missing key, so this only logs.
func registerSlackTools(tools *agent.ToolRegistry, cfg *core.SlackConfig, ks *keystore.Keystore) {
	name := channel.SlackTokenKeystoreName(cfg.Mode)
	tok := resolveChannelToken("", name, ks)
	if tok == "" {
		log.Warn().Str("mode", cfg.Mode).Str("keystore_name", name).Msg("slack tools not registered: token missing from keystore")
		return
	}
	client := slackapi.New(tok, "", nil)
	registered := append(agenttools.NewSlackReadTools(client, cfg.Mode), agenttools.NewSlackWriteTools(client)...)
	for _, t := range registered {
		tools.Register(t)
	}
	log.Info().Str("mode", cfg.Mode).Int("tools", len(registered)).Msg("slack tools registered")
}
