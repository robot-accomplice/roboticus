package daemon

import (
	"slices"

	"github.com/rs/zerolog/log"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

// appendCalendarGatedTools adds the calendar write tools to the gated set when the calendar is
// enabled. Every calendar write goes through the approval gate (EA-R15). The tools also refuse to
// write without a confirmed approval, so with approvals disabled they write nothing.
func appendCalendarGatedTools(cfg *core.Config, gated []string) []string {
	if cfg.Channels.Calendar == nil || !cfg.Channels.Calendar.Enabled {
		return gated
	}
	for _, name := range agenttools.CalendarWriteTools {
		if !slices.Contains(gated, name) {
			gated = append(gated, name)
		}
	}
	warnUngatedCalendar(cfg)
	return gated
}

// warnUngatedCalendar tells the operator, at boot, that the calendar write tools cannot write when
// approvals are disabled. The tools fail closed: they write only after a person approved the call,
// and with approvals.enabled=false no person is asked.
func warnUngatedCalendar(cfg *core.Config) {
	if cfg.Approvals.Enabled {
		return
	}
	const msg = "the calendar write tools are in the gated set, but approvals.enabled=false so no person can approve a write: every calendar create, update and cancel is refused. Set approvals.enabled=true to let the agent write to the calendar after approval."
	bootAdvisory(msg, func() {
		log.Warn().Strs("tools", agenttools.CalendarWriteTools).Bool("approvals_enabled", false).Msg(msg)
	})
}
