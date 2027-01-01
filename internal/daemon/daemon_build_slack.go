package daemon

import (
	"slices"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// appendSlackGatedTools adds the Slack post and reaction tools to the gated set when Slack is
// enabled. A post or a reaction speaks for the EA where other people see it, so a person approves
// each one. The tools also refuse without a confirmed approval, so with approvals disabled they
// post nothing.
func appendSlackGatedTools(cfg *core.Config, gated []string) []string {
	if cfg.Channels.Slack == nil || !cfg.Channels.Slack.Enabled {
		return gated
	}
	for _, name := range agenttools.SlackWriteTools {
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
	}
	warnUngatedSlack(cfg)
	return gated
}

// warnUngatedSlack tells the operator, at boot, that the Slack post and reaction tools cannot run
// when approvals are disabled: no person can approve a call, and the tools fail closed.
func warnUngatedSlack(cfg *core.Config) {
	if cfg.Approvals.Enabled {
		return
	}
	const msg = "the Slack post and reaction tools are in the gated set, but approvals.enabled=false so no person can approve them: every slack_post_message and slack_add_reaction is refused. Set approvals.enabled=true to let the agent post in Slack after approval."
	bootAdvisory(msg, func() {
		log.Warn().Strs("tools", agenttools.SlackWriteTools).Bool("approvals_enabled", false).Msg(msg)
	})
}
