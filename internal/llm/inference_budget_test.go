package llm

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

// These tests exist because the daily inference budget SHIPPED AS DECORATION. The value was fully
// plumbed (config -> TreasuryConfig -> policy, default $50) and documented to operators as an
// enforced cap, including in the embedded pack the agent quotes back as source-backed fact, while
// wallet.CheckInferenceBudget had zero non-test callers and real autonomous spend was bounded only
// by provider credit. The v1.7.0 ABORT premortem found it.
//
// So the assertions here are about ENFORCEMENT REACHING THE SINK, not about arithmetic. A test
// that only proved "spent > budget returns an error" would have passed against the shipped defect
// too, because that function was always correct. What was missing was anyone calling it.

// seedCost writes a row the ceiling must count.
func seedCost(t *testing.T, svc *Service, cost float64) {
	t.Helper()
	if _, err := svc.store.ExecContext(context.Background(),
		`INSERT INTO inference_costs (id, model, provider, tokens_in, tokens_out, cost, tier, turn_id, created_at)
		 VALUES (?, 'm', 'p', 0, 0, ?, 'cloud', 't', datetime('now'))`,
		fmt.Sprintf("seed-%f", cost), cost); err != nil {
		t.Fatalf("seed cost: %v", err)
	}
	svc.spend.mu.Lock()
	svc.spend.at = svc.spend.at.Add(-dailySpendTTL * 2) // force a re-read rather than the memo
	svc.spend.mu.Unlock()
}

type stubAuthorizer struct {
	allow  bool
	asked  int
	spent  float64
	budget float64
}

func (a *stubAuthorizer) AuthorizeOverspend(_ context.Context, spent, budget float64) bool {
	a.asked++
	a.spent, a.budget = spent, budget
	return a.allow
}

func budgetService(t *testing.T, budget float64, auth SpendAuthorizer) *Service {
	t.Helper()
	svc, err := NewService(ServiceConfig{
		Providers:            []Provider{{Name: "p", URL: "http://test", Format: FormatOpenAI, IsLocal: true}},
		DailyInferenceBudget: budget,
		SpendAuthorizer:      auth,
	}, tempStore(t))
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return svc
}

// TestInferenceBudget_UnderBudgetProceeds is the control. Without it every other assertion here is
// satisfied by a gate that refuses unconditionally.
func TestInferenceBudget_UnderBudgetProceeds(t *testing.T) {
	svc := budgetService(t, 10.0, nil)
	seedCost(t, svc, 1.25)

	if err := svc.checkInferenceBudget(context.Background(), 10.0); err != nil {
		t.Fatalf("spend of $1.25 against a $10 budget must proceed, got: %v", err)
	}
}

// TestInferenceBudget_UnattendedRunRefuses. Nil authorizer means there is nobody to ask, so the
// ceiling is enforced rather than the run stalling on a decision that will never be made.
func TestInferenceBudget_UnattendedRunRefuses(t *testing.T) {
	svc := budgetService(t, 5.0, nil)
	seedCost(t, svc, 5.0)

	err := svc.checkInferenceBudget(context.Background(), 5.0)
	if err == nil {
		t.Fatal("an unattended run at the budget must refuse: with no operator to ask, spending " +
			"past a configured hard limit is exactly what the limit exists to prevent")
	}
	// The operator reads this on a failed turn and must be able to tell it from a provider outage.
	for _, want := range []string{"daily inference budget", "5.00"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q omits %q, so a budget stop is indistinguishable from an outage",
				err.Error(), want)
		}
	}
}

// TestInferenceBudget_AttendedRunAsksTheOperator is the behaviour chosen for this release: the
// decision belongs to the operator IN THE INSTANCE, not to a policy fixed at config time.
func TestInferenceBudget_AttendedRunAsksTheOperator(t *testing.T) {
	auth := &stubAuthorizer{allow: true}
	svc := budgetService(t, 5.0, auth)
	seedCost(t, svc, 7.5)

	if err := svc.checkInferenceBudget(context.Background(), 5.0); err != nil {
		t.Fatalf("operator approved the overspend, so the turn must proceed, got: %v", err)
	}
	if auth.asked != 1 {
		t.Fatalf("authorizer asked %d times, want exactly 1", auth.asked)
	}
	// The operator cannot make this decision without both figures.
	if auth.spent != 7.5 || auth.budget != 5.0 {
		t.Errorf("authorizer saw spent=%v budget=%v, want 7.5 and 5.0: a prompt that cannot state "+
			"what has been spent asks the operator to decide blind", auth.spent, auth.budget)
	}
}

func TestInferenceBudget_OperatorDenialStopsTheTurn(t *testing.T) {
	auth := &stubAuthorizer{allow: false}
	svc := budgetService(t, 5.0, auth)
	seedCost(t, svc, 6.0)

	if err := svc.checkInferenceBudget(context.Background(), 5.0); err == nil {
		t.Fatal("the operator declined the overspend and the turn proceeded anyway, which makes " +
			"the prompt decorative")
	}
	if auth.asked != 1 {
		t.Errorf("authorizer asked %d times, want 1", auth.asked)
	}
}

// TestInferenceBudget_UnsetBudgetImposesNoCeiling pins the 0 = auto convention. Without it, every
// existing deployment that never set a budget would start refusing turns on upgrade.
func TestInferenceBudget_UnsetBudgetImposesNoCeiling(t *testing.T) {
	auth := &stubAuthorizer{allow: false}
	svc := budgetService(t, 0, auth)
	seedCost(t, svc, 999.0)

	if err := svc.checkInferenceBudget(context.Background(), 0); err != nil {
		t.Fatalf("budget 0 means unset, so no ceiling applies, got: %v", err)
	}
	if auth.asked != 0 {
		t.Errorf("authorizer was asked %d times with no budget configured; an operator must not be "+
			"prompted about a limit they never set", auth.asked)
	}
}

// TestInferenceBudget_UnreadableSpendRefusesRatherThanAssumingZero is the fail-closed assertion,
// and it is the one that matters most. "I cannot tell what has been spent" must never be silently
// converted into "nothing has been spent": the single condition under which the ceiling most needs
// to hold is the one where a fail-open guard would vanish.
func TestInferenceBudget_UnreadableSpendRefusesRatherThanAssumingZero(t *testing.T) {
	svc := budgetService(t, 5.0, &stubAuthorizer{allow: true})
	if err := svc.store.Close(); err != nil {
		t.Fatalf("close store: %v", err)
	}
	svc.spend.mu.Lock()
	svc.spend.at = svc.spend.at.Add(-dailySpendTTL * 2)
	svc.spend.mu.Unlock()

	err := svc.checkInferenceBudget(context.Background(), 5.0)
	if err == nil {
		t.Fatal("an unreadable spend total was treated as $0 spent and the turn proceeded: this is " +
			"a fail-OPEN money guard, which is worse than no guard because it reads as protection")
	}
	if !strings.Contains(err.Error(), "daily inference spend") {
		t.Errorf("error %q does not name the read failure, so an RCA cannot tell a broken store "+
			"from a genuinely exhausted budget", err.Error())
	}
}

// TestInferenceBudget_NoStoreRefuses. Same fail-closed rule for a service with no store at all.
func TestInferenceBudget_NoStoreRefuses(t *testing.T) {
	svc, err := NewService(ServiceConfig{
		Providers:            []Provider{{Name: "p", URL: "http://test", Format: FormatOpenAI, IsLocal: true}},
		DailyInferenceBudget: 5.0,
	}, nil)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if err := svc.checkInferenceBudget(context.Background(), 5.0); err == nil {
		t.Fatal("a service that cannot measure spend must not authorize spending against a budget")
	}
}

// TestInferenceBudget_BurstInsideTheMemoWindowIsCounted. The memo exists so a contended state.db
// is not hit on every inference, but a cache that ignores in-flight spend lets a burst of
// expensive calls each pass a budget the first of them already exhausted.
func TestInferenceBudget_BurstInsideTheMemoWindowIsCounted(t *testing.T) {
	svc := budgetService(t, 5.0, nil)
	seedCost(t, svc, 4.0)

	if err := svc.checkInferenceBudget(context.Background(), 5.0); err != nil {
		t.Fatalf("at $4.00 of $5.00 the turn must proceed, got: %v", err)
	}
	// A call lands and is recorded. The memo is still warm, so only noteSpend can reflect it.
	svc.noteSpend(2.0)

	if err := svc.checkInferenceBudget(context.Background(), 5.0); err == nil {
		t.Fatal("spend recorded inside the memo TTL was invisible to the ceiling, so a burst of " +
			"calls in one window can each pass a budget the first already exhausted")
	}
}

// TestInferenceBudget_CompleteIsGated is the test that would have caught the shipped defect. The
// others exercise checkInferenceBudget directly; this one drives the PUBLIC entry point every
// caller in the process uses, and fails if the gate is ever unwired from it.
func TestInferenceBudget_CompleteIsGated(t *testing.T) {
	svc := budgetService(t, 1.0, nil)
	seedCost(t, svc, 2.0)

	_, err := svc.Complete(context.Background(), &Request{
		Model:    "p/m",
		Messages: []Message{{Role: "user", Content: "hello"}},
	})
	if err == nil {
		t.Fatal("Complete proceeded past an exhausted budget: the ceiling is not wired into the " +
			"path every caller actually uses, which is precisely how it shipped as decoration")
	}
	if !strings.Contains(err.Error(), "daily inference budget") {
		t.Fatalf("Complete failed for some other reason (%v); this test proves nothing about the "+
			"budget unless the refusal is the budget's", err)
	}
}

// TestInferenceBudget_StreamIsGated. Stream is the SECOND sink and the interactive one. Gating
// only Complete would have left the busiest spender uncapped while the cap still read as enforced
// everywhere it is documented, which is the same defect this change exists to fix, one layer in.
func TestInferenceBudget_StreamIsGated(t *testing.T) {
	svc := budgetService(t, 1.0, nil)
	seedCost(t, svc, 2.0)

	chunks, errs := svc.Stream(context.Background(), &Request{
		Model:    "p/m",
		Messages: []Message{{Role: "user", Content: "hello"}},
	})

	var got error
	select {
	case got = <-errs:
	case <-time.After(5 * time.Second):
		t.Fatal("Stream neither refused nor errored within 5s")
	}
	if got == nil || !strings.Contains(got.Error(), "daily inference budget") {
		t.Fatalf("Stream proceeded past an exhausted budget (err=%v): the interactive path spends "+
			"the most and was not covered by the ceiling", got)
	}
	// A refusal must not hand back a channel that never closes: a ranging consumer would hang.
	select {
	case _, open := <-chunks:
		if open {
			t.Error("refused stream produced a chunk")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the chunk channel of a refused stream was never closed, so a ranging consumer " +
			"blocks forever on a stream that will never produce anything")
	}
}
