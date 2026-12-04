package core

import "testing"

// Email is a chat connector and still cannot decide an approval (KOP-310). A system surface is not
// a chat at all.
func TestChannelCanDecideApproval(t *testing.T) {
	for name, want := range map[string]bool{
		ChannelTelegram: true, ChannelSlack: true, "Slack": true, ChannelDiscord: true,
		ChannelEmail: false, " EMAIL ": false, ChannelControl: false, ChannelAPI: false, "": false,
	} {
		if got := ChannelCanDecideApproval(name); got != want {
			t.Errorf("ChannelCanDecideApproval(%q) = %v, want %v", name, got, want)
		}
	}
}
