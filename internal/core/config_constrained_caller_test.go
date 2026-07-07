package core

import "testing"

// TestLocalChatHostConfig_ConstrainedCallerActive encodes the promotion of
// LittleLamb from an opt-IN backstop to the default-ON deterministic tool-caller:
// when the bundled chat sidecar is enabled, the constrained router is active
// UNLESS explicitly opted out (nil pointer = default on). It can never be active
// without the sidecar (Enable=false), since it routes through that sidecar's
// grammar /completion endpoint.
func TestLocalChatHostConfig_ConstrainedCallerActive(t *testing.T) {
	tru, fls := true, false
	cases := []struct {
		name   string
		enable bool
		flag   *bool
		want   bool
	}{
		{"default-on when host enabled + flag unset", true, nil, true},
		{"explicit opt-out", true, &fls, false},
		{"explicit on", true, &tru, true},
		{"host disabled -> never active (no sidecar to route through)", false, nil, false},
		{"host disabled + explicit on -> still inactive", false, &tru, false},
	}
	for _, c := range cases {
		h := LocalChatHostConfig{Enable: c.enable, EnableConstrainedCaller: c.flag}
		if got := h.ConstrainedCallerActive(); got != c.want {
			t.Errorf("%s: ConstrainedCallerActive() = %v, want %v", c.name, got, c.want)
		}
	}
}
