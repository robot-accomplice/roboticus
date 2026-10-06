package agent

import (
	"slices"
	"testing"

	"kopos/internal/core"
)

// The loop is the only hop between operator config and the bash tool. If it drops the fields,
// the tool sees its zero value (confined) and an operator's opt-out or extra roots are silently
// ignored; the reverse mistake would unconfine every turn.
func TestBuildToolContext_CarriesBashConfinement(t *testing.T) {
	l := &Loop{config: LoopConfig{BashUnconfined: true, BashExtraWritableRoots: []string{"/srv/build"}}}
	tctx := l.buildToolContext(NewSession("s", "agent", "Agent"))
	if !tctx.BashUnconfined {
		t.Error("the operator's opt-out did not reach the tool")
	}
	if !slices.Equal(tctx.BashExtraWritableRoots, []string{"/srv/build"}) {
		t.Errorf("BashExtraWritableRoots = %v, want [/srv/build]", tctx.BashExtraWritableRoots)
	}
	if (&Loop{}).buildToolContext(NewSession("s", "agent", "Agent")).BashUnconfined {
		t.Error("a loop built without the field must confine bash")
	}
}

// The loop is also the only hop between the turn's resolved authority and a tool that persists
// work for later (the cron tool). Dropped, every agent-created cron job would record External.
func TestBuildToolContext_CarriesTurnAuthority(t *testing.T) {
	session := NewSession("s", "agent", "Agent")
	session.Authority = core.AuthorityPeer
	if got := (&Loop{}).buildToolContext(session).Authority; got != core.AuthorityPeer {
		t.Fatalf("tool context authority = %v; want the session's Peer", got)
	}
}
