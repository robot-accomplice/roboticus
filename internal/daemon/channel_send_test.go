package daemon

import (
	"slices"
	"testing"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/channel"
	"roboticus/internal/core"
)

func cfgWithTelegram(enabled bool) *core.Config {
	cfg := core.DefaultConfig()
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: enabled}
	cfg.Approvals.Enabled = true
	return &cfg
}

// channel_send must register where the persona surface can see it. Boot phase 5 registers the
// tools, phase 7 resolves the FROZEN persona surface and phase 8 builds the router. A name no
// registry provides is dropped at resolve time, so a router-phase registration would leave
// channel_send out of the surface with no error. BuiltinToolNames runs the same registration,
// so this test fails if the tool ever moves to a later phase.
func TestBuiltinToolNames_IncludesChannelSendWhenAChatChannelIsOn(t *testing.T) {
	if got := BuiltinToolNames(cfgWithTelegram(true)); !slices.Contains(got, agenttools.ToolChannelSend) {
		t.Errorf("%s is not registered with telegram enabled", agenttools.ToolChannelSend)
	}
	if got := BuiltinToolNames(cfgWithTelegram(false)); slices.Contains(got, agenttools.ToolChannelSend) {
		t.Errorf("%s is registered with no sendable channel enabled", agenttools.ToolChannelSend)
	}
}

// Slack is excluded: slack_post_message owns posting in Slack. Enabling Slack alone must not
// put a general send tool in the surface, or the model has two ways to post one message.
func TestSendableChannelEnabled_IgnoresTheExcludedChannels(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Channels.Slack = &core.SlackConfig{Enabled: true}
	if sendableChannelEnabled(&cfg) {
		t.Error("slack alone counts as a sendable channel; it has its own post tool")
	}
	cfg.Channels.Telegram = &core.TelegramConfig{Enabled: true}
	if !sendableChannelEnabled(&cfg) {
		t.Error("telegram enabled, but no sendable channel was found")
	}
}

// A message the agent starts speaks for the principal to another person, so it runs only after
// a person clears it. The gate is what makes the tool's ConsentConfirmed check reachable.
func TestAppendChannelSendGatedTools_GatesTheToolWhenItIsRegistered(t *testing.T) {
	if got := appendChannelSendGatedTools(cfgWithTelegram(true), nil); !slices.Contains(got, agenttools.ToolChannelSend) {
		t.Errorf("gated set = %v, want it to hold %s", got, agenttools.ToolChannelSend)
	}
	if got := appendChannelSendGatedTools(cfgWithTelegram(false), nil); len(got) != 0 {
		t.Errorf("gated set = %v, want empty with no sendable channel", got)
	}
	// The gated set is composed from several appenders, so a second pass must not duplicate.
	twice := appendChannelSendGatedTools(cfgWithTelegram(true), appendChannelSendGatedTools(cfgWithTelegram(true), nil))
	if len(twice) != 1 {
		t.Errorf("gated set = %v, want one entry after two passes", twice)
	}
}

// A nil router is the state at boot phase 5 and on the CLI's throwaway registry. It must fail
// loud, as channelTestSender does, never send nothing and report success.
func TestRouterChannelSender_FailsLoudWithoutARouter(t *testing.T) {
	s := &routerChannelSender{router: func() *channel.Router { return nil }}
	if err := s.SendOnChannel(t.Context(), "telegram", "1", "hi", "k"); err == nil {
		t.Error("send with no router returned nil; it must report the failure")
	}
	if got := s.RegisteredChannels(); len(got) != 0 {
		t.Errorf("registered channels = %v, want none with no router", got)
	}
}
