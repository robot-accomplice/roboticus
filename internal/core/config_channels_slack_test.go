package core

import (
	"strings"
	"testing"
)

// The two modes act as different Slack identities (the EA's own user or the app's bot), so an
// enabled channel must name one. A silent default would let the EA act as an identity the
// operator did not choose.
func TestValidateSlack_EnabledChannelNeedsAKnownMode(t *testing.T) {
	for _, tc := range []struct {
		name    string
		slack   *SlackConfig
		wantErr bool
	}{
		{"absent", nil, false},
		{"disabled without mode", &SlackConfig{}, false},
		{"enabled without mode", &SlackConfig{Enabled: true}, true},
		{"enabled with unknown mode", &SlackConfig{Enabled: true, Mode: "admin"}, true},
		{"enabled with wrong case", &SlackConfig{Enabled: true, Mode: "User"}, true},
		{"user mode", &SlackConfig{Enabled: true, Mode: SlackModeUser}, false},
		{"bot mode", &SlackConfig{Enabled: true, Mode: SlackModeBot}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.Channels.Slack = tc.slack
			err := cfg.Validate()
			if tc.wantErr != (err != nil) {
				t.Fatalf("Validate() = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr && !strings.Contains(err.Error(), "channels.slack.mode") {
				t.Fatalf("error must name channels.slack.mode, got %v", err)
			}
		})
	}
}
