package wallet

import (
	"math"
	"strings"
	"testing"
)

// The value that defeated the original guard, pinned by name because it is not an obvious one.
//
// float64(math.MaxInt64) is NOT MaxInt64. The true value is unrepresentable so it rounds UP to
// 9223372036854775808 = 2^63, one MORE than MaxInt64. A guard written `v > float64(math.MaxInt64)`
// therefore cannot reject 2^63 itself - and 2^63 is precisely the value whose int64 conversion Go
// leaves implementation-defined, saturating to MaxInt64 on arm64.
func TestInt64FromRoundedFloat_RejectsTwoToThe63(t *testing.T) {
	twoTo63 := float64(math.MaxInt64) // == 2^63 exactly
	if twoTo63 != math.Exp2(63) {
		t.Fatalf("precondition: float64(MaxInt64) should be 2^63, got %.0f", twoTo63)
	}
	if _, err := int64FromRoundedFloat(twoTo63, "amount"); err == nil {
		t.Error("2^63 was accepted; it saturates on conversion and is the value the original `>` guard let through")
	}
	// One representable step below 2^63 is a legal int64 and must be accepted, so the fix cannot be
	// "reject anything large".
	below := math.Nextafter(twoTo63, 0)
	if _, err := int64FromRoundedFloat(below, "amount"); err != nil {
		t.Errorf("the largest float below 2^63 is a valid int64 and must be accepted: %v", err)
	}
}

// The negative bound is deliberately asymmetric, and the asymmetry is the correct behaviour rather
// than an oversight: math.MinInt64 is -2^63, which IS exactly representable, so -2^63 is a legal
// result and only values strictly below it are out of range.
func TestInt64FromRoundedFloat_NegativeBoundIsInclusive(t *testing.T) {
	minInt := float64(math.MinInt64) // -2^63, exact
	got, err := int64FromRoundedFloat(minInt, "amount")
	if err != nil {
		t.Fatalf("-2^63 is exactly representable and must be accepted: %v", err)
	}
	if got != math.MinInt64 {
		t.Errorf("got %d, want %d", got, int64(math.MinInt64))
	}
	if _, err := int64FromRoundedFloat(math.Nextafter(minInt, math.Inf(-1)), "amount"); err == nil {
		t.Error("a value below -2^63 was accepted")
	}
}

func TestInt64FromRoundedFloat_RejectsNonFinite(t *testing.T) {
	for _, v := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if _, err := int64FromRoundedFloat(v, "amount"); err == nil {
			t.Errorf("non-finite %v was accepted", v)
		}
	}
}

// The error must name WHAT was out of range. A money path that reports "out of range" without saying
// which quantity leaves an operator guessing at which field of a payment was wrong.
func TestInt64FromRoundedFloat_ErrorNamesTheQuantity(t *testing.T) {
	_, err := int64FromRoundedFloat(math.Exp2(63), "payment amount in base units")
	if err == nil {
		t.Fatal("expected an error")
	}
	if !strings.Contains(err.Error(), "payment amount in base units") {
		t.Errorf("error does not name the quantity: %v", err)
	}
}

// MoneyFromDollars is one of the two sinks. An amount past the ceiling must ERROR, not quietly become
// a different amount: it previously returned MaxInt64 cents with a nil error, so a caller asking for
// $9.2e16 was handed a value it never requested and no indication anything was wrong.
func TestMoneyFromDollars_RejectsSaturatingAmount(t *testing.T) {
	if m, err := MoneyFromDollars(float64(math.MaxInt64) / 100.0); err == nil {
		t.Errorf("out-of-range dollars accepted, yielding %d cents with no error", m.Cents())
	}
	// Ordinary money still works, so the guard is not simply refusing large-ish values.
	for dollars, wantCents := range map[float64]int64{
		12.34: 1234, 0.01: 1, 0: 0, -5.5: -550, 1e12: 100000000000000,
	} {
		m, err := MoneyFromDollars(dollars)
		if err != nil {
			t.Errorf("MoneyFromDollars(%v) errored: %v", dollars, err)
			continue
		}
		if m.Cents() != wantCents {
			t.Errorf("MoneyFromDollars(%v) = %d cents, want %d", dollars, m.Cents(), wantCents)
		}
	}
}
