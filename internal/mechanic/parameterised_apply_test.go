package mechanic

import (
	"context"
	"testing"
)

// paramDomain implements BOTH repair interfaces so the test can prove which one
// the runner picks.
type paramDomain struct {
	gotInputs map[string]ActionInputs
	viaPlain  bool
}

func (d *paramDomain) Name() string   { return "param-test" }
func (d *paramDomain) Tier() RiskTier { return TierProposeOnly }

func (d *paramDomain) Repair(_ context.Context, _ bool) (DomainReport, error) {
	return DomainReport{Domain: d.Name()}, nil
}

func (d *paramDomain) RepairSelected(_ context.Context, _ Selection) (DomainReport, error) {
	d.viaPlain = true
	return DomainReport{Domain: d.Name()}, nil
}

func (d *paramDomain) RepairSelectedWithInputs(_ context.Context, _ Selection, inputs map[string]ActionInputs) (DomainReport, error) {
	d.gotInputs = inputs
	return DomainReport{Domain: d.Name()}, nil
}

// A domain that asks the operator a question must receive the answer.
//
// Encodes WHY the parameterised path is preferred over the plain selective one:
// routing a question-asking domain to RepairSelected silently DROPS the values it
// declared Action.Inputs to collect, so it would apply with the question
// unanswered rather than not applying at all. Banning a model that is currently
// primary is the case that forced this: the replacement cannot be detected, only
// supplied, and an apply that ignores it leaves the instance with no primary.
func TestRepairDomain_PrefersParameterisedApplyAndDeliversInputs(t *testing.T) {
	d := &paramDomain{}
	sel := Selection{"pinban:ollama/x:unpin": true}
	inputs := map[string]ActionInputs{
		"pinban:ollama/x:unpin": {"replacement_primary": "ollama/healthy"},
	}

	if _, err := repairDomain(context.Background(), d, true, sel, inputs); err != nil {
		t.Fatalf("repairDomain: %v", err)
	}

	if d.viaPlain {
		t.Fatal("dispatched to RepairSelected, which discards the operator's answers")
	}
	got := d.gotInputs["pinban:ollama/x:unpin"]["replacement_primary"]
	if got != "ollama/healthy" {
		t.Fatalf("replacement_primary = %q, want the operator's answer to reach the domain", got)
	}
}

// Propose mode must never take an apply path, parameterised or otherwise.
func TestRepairDomain_ProposeDoesNotApply(t *testing.T) {
	d := &paramDomain{}
	if _, err := repairDomain(context.Background(), d, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	if d.viaPlain || d.gotInputs != nil {
		t.Fatal("propose mode reached an apply path")
	}
}

// A domain with no questions is unaffected: it still gets the plain selective
// path. Encodes WHY: the affordance is additive, and every existing domain must
// keep working without implementing anything new.
func TestRepairDomain_PlainSelectiveDomainIsUnaffected(t *testing.T) {
	d := &plainSelectiveDomain{}
	if _, err := repairDomain(context.Background(), d, true, Selection{"k": true}, nil); err != nil {
		t.Fatal(err)
	}
	if !d.called {
		t.Fatal("a domain without Inputs must still route to RepairSelected")
	}
}

type plainSelectiveDomain struct{ called bool }

func (d *plainSelectiveDomain) Name() string   { return "plain-test" }
func (d *plainSelectiveDomain) Tier() RiskTier { return TierProposeOnly }
func (d *plainSelectiveDomain) Repair(_ context.Context, _ bool) (DomainReport, error) {
	return DomainReport{Domain: d.Name()}, nil
}
func (d *plainSelectiveDomain) RepairSelected(_ context.Context, _ Selection) (DomainReport, error) {
	d.called = true
	return DomainReport{Domain: d.Name()}, nil
}
