// Code organization: part of package core, split from config_validation_coherence.go
// (~500-line cap).

package core

import "strings"

// Model policy states that remove a model from live routing. Duplicated from the
// llm package's vocabulary rather than imported because llm imports core, not the
// reverse; the config is the authority for what an operator wrote.
const (
	modelStateDisabled      = "disabled"
	modelStateBenchmarkOnly = "benchmark_only"
)

// PinBanConflict is one model that is simultaneously routed to and banned.
//
// It is reported rather than rejected. Both settings are deliberate operator acts,
// so the framework cannot know which one is stale, and refusing to boot would
// punish the operator for a contradiction only they can resolve. Silently honouring
// either side is worse: honouring the pin crosses a ban that carries a recorded
// reason, and honouring the ban defeats an explicit pin. Surfacing the choice is
// the only honest outcome.
type PinBanConflict struct {
	Model string
	// Role is how the model is routed to: "primary", "fallback", or "chat_host_pin".
	Role string
	// State is the banning policy state, so the alert can name the ban rather than
	// just assert one.
	State string
	// Reason is the operator's own recorded justification for the ban, which is what
	// makes the choice answerable instead of a bare contradiction.
	Reason string
}

// PinBanConflicts reports every model this config both routes to and bans.
//
// One detection shared by every surface that needs it: the startup alert, the
// mechanic's config domain, and the API routes behind the pin/ban modals. A second
// implementation would drift from this one and the surfaces would disagree about
// whether a conflict exists.
func (c *Config) PinBanConflicts() []PinBanConflict {
	if len(c.Models.Policy) == 0 {
		return nil
	}
	var out []PinBanConflict
	for _, r := range c.routedModels() {
		policy, ok := c.Models.Policy[r.model]
		if !ok {
			continue
		}
		if !bansLiveRouting(policy.State) {
			continue
		}
		out = append(out, PinBanConflict{
			Model:  r.model,
			Role:   r.role,
			State:  strings.TrimSpace(strings.ToLower(policy.State)),
			Reason: policy.HumanReason,
		})
	}
	return out
}

type routedModel struct {
	model string
	role  string
}

// routedModels lists every model the config directs traffic to, tagged with how.
// The chat-host GGUF counts: an operator who pinned a weight file has named a model
// just as much as one who set models.primary, and the modals must speak about both.
func (c *Config) routedModels() []routedModel {
	var out []routedModel
	if m := strings.TrimSpace(c.Models.Primary); m != "" {
		out = append(out, routedModel{model: m, role: "primary"})
	}
	for _, m := range c.Models.Fallback {
		if m = strings.TrimSpace(m); m != "" {
			out = append(out, routedModel{model: m, role: "fallback"})
		}
	}
	if c.Models.LocalChatHost.Enable {
		if f := strings.TrimSpace(c.Models.LocalChatHost.GGUF.File); f != "" {
			out = append(out, routedModel{model: f, role: "chat_host_pin"})
		}
	}
	return out
}

func bansLiveRouting(state string) bool {
	switch strings.TrimSpace(strings.ToLower(state)) {
	case modelStateDisabled, modelStateBenchmarkOnly:
		return true
	default:
		return false
	}
}
