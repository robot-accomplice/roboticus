package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/api"
	"roboticus/internal/core"
)

// KOP-429. The banner printed "localhost:<port>" whatever server.bind said, so an operator who
// bound 0.0.0.0 was told the API was loopback-only while it listened on every interface. The
// banner must print the address the listener uses, and a non-loopback bind must raise a warning
// the operator sees at boot and on the dashboard.
func TestAnnounceAPIBind_NonLoopbackIsShownAndWarned(t *testing.T) {
	core.ResetSystemWarningsForTest()
	t.Cleanup(core.ResetSystemWarningsForTest)

	out := captureStderr(t, func() {
		announceAPIBind(api.ServerConfig{Bind: "0.0.0.0", Port: 18789})
	})
	if !strings.Contains(out, "0.0.0.0:18789") {
		t.Errorf("banner does not show the real bind address; got %q", out)
	}
	if !hasSystemWarning(core.WarningCodeAPIBindNotLoopback) {
		t.Errorf("non-loopback bind raised no system warning")
	}
}

// A loopback bind is the safe default: it must not raise a warning, or the warning becomes
// noise the operator learns to ignore.
func TestAnnounceAPIBind_LoopbackRaisesNoWarning(t *testing.T) {
	for _, bind := range []string{"localhost", "127.0.0.1", "::1"} {
		core.ResetSystemWarningsForTest()
		_ = captureStderr(t, func() {
			announceAPIBind(api.ServerConfig{Bind: bind, Port: 18789})
		})
		if hasSystemWarning(core.WarningCodeAPIBindNotLoopback) {
			t.Errorf("loopback bind %q raised the non-loopback warning", bind)
		}
	}
	core.ResetSystemWarningsForTest()
}

func hasSystemWarning(code string) bool {
	for _, w := range core.SystemWarningsSnapshot() {
		if w.Code == code {
			return true
		}
	}
	return false
}
