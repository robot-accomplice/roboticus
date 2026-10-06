package admin

import (
	"context"
	"io"
	"os"
	"testing"
	"time"

	"github.com/spf13/viper"

	"kopos/internal/core"
	"kopos/internal/db"
	"kopos/internal/mechanic"
	"kopos/testutil"
)

// TestSplitProposals_GroupsByKeyAndSeparatesInformational pins how the walk carves
// a domain's proposals into decision units: fine-grained items (distinct keys) stay
// separate so each can be accepted independently; shared-key items collapse into one
// all-or-nothing unit; and keyless (manual / dead-ref) proposals are separated out
// so they are shown but never prompted or applied.
func TestSplitProposals_GroupsByKeyAndSeparatesInformational(t *testing.T) {
	proposed := []mechanic.Action{
		{Key: "skill:a", Summary: "retire a"},
		{Key: "skill:b", Summary: "retire b"},
		{Key: "config:repairs", Summary: "field1"},
		{Key: "config:repairs", Summary: "field2"},
		{Summary: "manual security finding"}, // keyless => informational
	}
	units, info := splitProposals(proposed)

	if len(units) != 3 {
		t.Fatalf("expected 3 decision units (skill:a, skill:b, config:repairs), got %d", len(units))
	}
	if units[0].key != "skill:a" || units[1].key != "skill:b" || units[2].key != "config:repairs" {
		t.Fatalf("units lost first-seen order: %+v", units)
	}
	if len(units[2].actions) != 2 {
		t.Fatalf("shared-key config unit must group both repairs into one all-or-nothing unit, got %d actions", len(units[2].actions))
	}
	if len(info) != 1 || info[0].Summary != "manual security finding" {
		t.Fatalf("keyless proposal must be separated as informational, got %+v", info)
	}
}

// TestWalkDomainUnits_YesNoAllNone pins the yes/no/all/none selection semantics,
// with all/none scoped to the CURRENT domain: yes accepts one unit, no declines one
// and keeps going, all accepts every remaining unit, none declines every remaining
// unit.
func TestWalkDomainUnits_YesNoAllNone(t *testing.T) {
	restore := quietColor(t)
	defer restore()

	units := []keyedUnit{
		{key: "k1", actions: []mechanic.Action{{Key: "k1", Summary: "1"}}},
		{key: "k2", actions: []mechanic.Action{{Key: "k2", Summary: "2"}}},
		{key: "k3", actions: []mechanic.Action{{Key: "k3", Summary: "3"}}},
		{key: "k4", actions: []mechanic.Action{{Key: "k4", Summary: "4"}}},
	}

	// k1=yes, k2=no, k3=all  =>  k1, k3, k4 accepted; k2 declined; k4 never prompted.
	prompt := scriptedPrompter(decideYes, decideNo, decideAllInDomain)
	sel := mechanic.Selection{}
	getOut := captureStdout(t)
	accepted := walkDomainUnits("test", units, sel, prompt)
	_ = getOut()

	if !accepted {
		t.Fatal("walk accepted at least one unit; want accepted=true")
	}
	assertSelected(t, sel, map[string]bool{"k1": true, "k3": true, "k4": true})

	// none on the first unit declines the whole domain: nothing accepted.
	sel2 := mechanic.Selection{}
	getOut = captureStdout(t)
	accepted2 := walkDomainUnits("test", units, sel2, scriptedPrompter(decideNoneInDomain))
	_ = getOut()
	if accepted2 {
		t.Fatal("none on the first unit must decline the whole domain (accepted=false)")
	}
	if len(sel2) != 0 {
		t.Fatalf("none must accept nothing; got %v", sel2)
	}
}

// TestRepairMechanicDomains_AppliesAcceptedSubsetOnly proves the granular gate end
// to end through the real CLI path: with two stale skills, a prompter that accepts
// only the first retires that one and leaves the second enabled. It also declines
// every OTHER domain independently — declining those never blocks accepting a skill,
// and accepting a skill never drags an unrelated domain along.
func TestRepairMechanicDomains_AppliesAcceptedSubsetOnly(t *testing.T) {
	// Isolate HOME: an empty core.Config resolves the default instance dir, which opened the
	// operator's real ~/.kopos keystore until the pre-rename migration (fd1995e9) made that a write
	// the guard stops.
	testutil.SetHome(t, t.TempDir())
	restore := quietColor(t)
	defer restore()

	store := testutil.TempStore(t)
	cold := time.Now().UTC().AddDate(0, 0, -120).Format("2006-01-02T15:04:05Z")
	insertColdSkill(t, store, "s-1", "cold-alpha", cold)
	insertColdSkill(t, store, "s-2", "cold-beta", cold)

	cfg := &core.Config{}
	cfg.Learning.StaleProceduralDays = 30

	// Accept the first plugins-skills unit, decline the second; decline every other
	// domain wholesale so the two-item script is never consumed out from under us.
	skillScript := []mechanicDecision{decideYes, decideNo}
	i := 0
	prompt := func(domain string, _, _ int) mechanicDecision {
		if domain != mechanic.DomainPluginsSkills {
			return decideNoneInDomain
		}
		d := decideNo
		if i < len(skillScript) {
			d = skillScript[i]
		}
		i++
		return d
	}

	getOut := captureStdout(t)
	err := repairMechanicDomains(context.Background(), mechanic.Deps{Store: store, Config: cfg}, prompt)
	_ = getOut()
	if err != nil {
		t.Fatalf("repairMechanicDomains: %v", err)
	}

	// findStaleSkills orders by name, so cold-alpha is the first (accepted) unit.
	if got := skillEnabledFlagAdmin(t, store, "cold-alpha"); got != 0 {
		t.Fatal("accepted skill cold-alpha must be retired (enabled=0)")
	}
	if got := skillEnabledFlagAdmin(t, store, "cold-beta"); got != 1 {
		t.Fatal("declined skill cold-beta must stay enabled (enabled=1)")
	}
}

// TestPromptMechanicItem_ParsesTokens pins the interactive prompter's token
// grammar: y/yes accept, a/all accept the rest of the domain, none declines the
// rest, and everything else (n, no, empty, garbage) declines just this unit. EOF
// declines the rest of the domain, so a closed/piped stdin never applies anything.
func TestPromptMechanicItem_ParsesTokens(t *testing.T) {
	cases := []struct {
		in   string
		want mechanicDecision
	}{
		{"y\n", decideYes}, {"YES\n", decideYes},
		{"a\n", decideAllInDomain}, {"All\n", decideAllInDomain},
		{"none\n", decideNoneInDomain},
		{"n\n", decideNo}, {"no\n", decideNo}, {"\n", decideNo}, {"garble\n", decideNo},
	}
	for _, c := range cases {
		if got := withStdin(t, c.in, func() mechanicDecision { return promptMechanicItem("d", 1, 1) }); got != c.want {
			t.Errorf("promptMechanicItem(%q) = %d, want %d", c.in, got, c.want)
		}
	}
	// EOF (closed stdin, no line) is the safe default: decline the rest of the domain.
	if got := withStdin(t, "", func() mechanicDecision { return promptMechanicItem("d", 1, 1) }); got != decideNoneInDomain {
		t.Errorf("promptMechanicItem(EOF) = %d, want decideNoneInDomain", got)
	}
}

// withStdin redirects os.Stdin to a pipe carrying input for the duration of fn,
// then restores it. Prompt output is captured so the test stays quiet.
func withStdin(t *testing.T, input string, fn func() mechanicDecision) mechanicDecision {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}
	old := os.Stdin
	os.Stdin = r
	defer func() { os.Stdin = old }()
	go func() {
		_, _ = io.WriteString(w, input)
		_ = w.Close()
	}()
	getOut := captureStdout(t)
	got := fn()
	_ = getOut()
	return got
}

// quietColor forces color off for deterministic captured output and returns a
// restore func.
func quietColor(t *testing.T) func() {
	t.Helper()
	old := viper.GetString("color")
	viper.Set("color", "never")
	return func() { viper.Set("color", old) }
}

// scriptedPrompter returns a prompter that yields the given decisions in order,
// declining once the script is exhausted (safe default).
func scriptedPrompter(decisions ...mechanicDecision) mechanicItemPrompter {
	i := 0
	return func(string, int, int) mechanicDecision {
		if i >= len(decisions) {
			return decideNo
		}
		d := decisions[i]
		i++
		return d
	}
}

func assertSelected(t *testing.T, got mechanic.Selection, want map[string]bool) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("selection size mismatch: got %v, want %v", got, want)
	}
	for k := range want {
		if !got[k] {
			t.Fatalf("expected key %q selected; got %v", k, got)
		}
	}
}

func insertColdSkill(t *testing.T, store *db.Store, id, name, lastUsed string) {
	t.Helper()
	if _, err := store.ExecContext(context.Background(),
		`INSERT INTO skills (id, name, kind, source_path, content_hash, enabled, last_used_at)
		 VALUES (?, ?, 'instruction', '/skills/'||?||'.md', 'hash', 1, ?)`, id, name, id, lastUsed); err != nil {
		t.Fatalf("insert skill %q: %v", name, err)
	}
}
