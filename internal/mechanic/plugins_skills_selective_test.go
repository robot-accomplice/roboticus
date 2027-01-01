package mechanic

import (
	"context"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

// coldSkillTimestamp is a last_used_at value comfortably past the stale-skill
// retirement floor, so an inserted skill is reliably detected as stale.
func coldSkillTimestamp() string {
	return time.Now().UTC().AddDate(0, 0, -(staleSkillRetirementDays + 10)).Format("2006-01-02T15:04:05Z")
}

// TestPluginsSkillsRepairSelected_RetiresOnlySelected pins the headline granular-
// repair guarantee: on the confirmed apply pass ONLY the stale skills the operator
// accepted (by Selection key) are retired; the rest stay enabled. Without this a
// user who wants to retire one cold skill is forced to blanket-disable every cold
// skill in the same accept — the exact harm this change removes.
func TestPluginsSkillsRepairSelected_RetiresOnlySelected(t *testing.T) {
	store := testutil.TempStore(t)
	cold := coldSkillTimestamp()
	insertSkill(t, store, "s-1", "cold-one", 1, cold)
	insertSkill(t, store, "s-2", "cold-two", 1, cold)
	insertSkill(t, store, "s-3", "cold-three", 1, cold)

	cfg := &core.Config{}
	cfg.Learning.StaleProceduralDays = 30 // >0 keeps staleness detection enabled
	d := pluginsSkillsDomain{store: store, cfg: cfg}

	// Accept ONLY cold-two.
	rep, err := d.RepairSelected(context.Background(), Selection{skillKey("s-2"): true})
	if err != nil {
		t.Fatalf("RepairSelected: %v", err)
	}
	if len(rep.Applied) != 1 {
		t.Fatalf("expected exactly 1 applied action, got %d: %+v", len(rep.Applied), rep.Applied)
	}
	if got := skillEnabledFlag(t, store, "cold-two"); got != 0 {
		t.Fatal("accepted skill cold-two must be retired (enabled=0)")
	}
	for _, name := range []string{"cold-one", "cold-three"} {
		if got := skillEnabledFlag(t, store, name); got != 1 {
			t.Fatalf("declined skill %s must stay enabled (enabled=1); got %d", name, got)
		}
	}
}

// TestPluginsSkillsRepairSelected_NilAppliesAll pins that a nil Selection is
// wholesale: RepairSelected(nil) is behavior-identical to Repair(ctx, true), so the
// runner's existing "apply everything" path (no per-item selection) is unchanged.
func TestPluginsSkillsRepairSelected_NilAppliesAll(t *testing.T) {
	store := testutil.TempStore(t)
	cold := coldSkillTimestamp()
	insertSkill(t, store, "s-1", "cold-one", 1, cold)
	insertSkill(t, store, "s-2", "cold-two", 1, cold)

	cfg := &core.Config{}
	cfg.Learning.StaleProceduralDays = 30
	d := pluginsSkillsDomain{store: store, cfg: cfg}

	if _, err := d.RepairSelected(context.Background(), nil); err != nil {
		t.Fatalf("RepairSelected(nil): %v", err)
	}
	for _, name := range []string{"cold-one", "cold-two"} {
		if got := skillEnabledFlag(t, store, name); got != 0 {
			t.Fatalf("nil selection must retire all; %s still enabled", name)
		}
	}
}

// TestRunMechanic_ConfirmedApplyHonorsSelection pins that the SINGLE choke point
// (RunMechanic with Apply && Confirmed) routes the per-item Selection down to the
// selective domain: a skill excluded from the Selection is never retired even
// though the domain itself was confirmed. This is the guarantee that adding
// granularity did not weaken the tier-safety gate.
func TestRunMechanic_ConfirmedApplyHonorsSelection(t *testing.T) {
	store := testutil.TempStore(t)
	cold := coldSkillTimestamp()
	insertSkill(t, store, "s-1", "keep-me", 1, cold)
	insertSkill(t, store, "s-2", "retire-me", 1, cold)

	cfg := &core.Config{}
	cfg.Learning.StaleProceduralDays = 30
	deps := Deps{Store: store, Config: cfg}

	if _, err := RunMechanic(context.Background(), deps, Options{
		Domains:   []string{DomainPluginsSkills},
		Apply:     true,
		Confirmed: true,
		Selection: Selection{skillKey("s-2"): true},
	}); err != nil {
		t.Fatalf("RunMechanic: %v", err)
	}
	if got := skillEnabledFlag(t, store, "retire-me"); got != 0 {
		t.Fatal("selected skill retire-me must be retired (enabled=0)")
	}
	if got := skillEnabledFlag(t, store, "keep-me"); got != 1 {
		t.Fatal("unselected skill keep-me must stay enabled (enabled=1)")
	}
}

// TestSelectionAccepts pins the key-matching contract the whole feature rests on:
// an empty key is never applyable, a nil Selection accepts every non-empty key
// (wholesale), and a populated Selection accepts only the keys it holds.
func TestSelectionAccepts(t *testing.T) {
	if (Selection{}).Accepts("") || Selection(nil).Accepts("") {
		t.Fatal("an empty key must never be accepted (informational proposals)")
	}
	if !Selection(nil).Accepts("skill:x") {
		t.Fatal("a nil Selection must accept every non-empty key (wholesale)")
	}
	sel := Selection{"skill:x": true}
	if !sel.Accepts("skill:x") || sel.Accepts("skill:y") {
		t.Fatal("a populated Selection must accept only the keys it holds")
	}
}
