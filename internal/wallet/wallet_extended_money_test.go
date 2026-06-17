package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"math"
	"testing"
)

// ---------------------------------------------------------------------------
// secp256k1.go — Double, Money overflow, negative Money
// ---------------------------------------------------------------------------

func TestMoney_NegativeAmount(t *testing.T) {
	m := FromDollars(-5.50)
	if m.Cents() != -550 {
		t.Errorf("cents = %d, want -550", m.Cents())
	}
	s := m.String()
	if s != "$-5.50" {
		t.Errorf("String() = %q, want '$-5.50' (Rust parity: ${:.2} format)", s)
	}
}

func TestMoney_SmallCents(t *testing.T) {
	// Test padTwo with single-digit cents.
	m := FromDollars(1.05)
	if m.String() != "$1.05" {
		t.Errorf("String() = %q, want '$1.05'", m.String())
	}
	m2 := FromDollars(0.09)
	if m2.String() != "$0.09" {
		t.Errorf("String() = %q, want '$0.09'", m2.String())
	}
}

func TestMoney_AddOverflow(t *testing.T) {
	m := Money{cents: math.MaxInt64 - 10}
	result := m.Add(Money{cents: 100}) // would overflow
	if result.Cents() != math.MaxInt64 {
		t.Errorf("overflow add: cents = %d, want %d", result.Cents(), math.MaxInt64)
	}
}

func TestMoney_AddNegativeOverflow(t *testing.T) {
	m := Money{cents: math.MinInt64 + 10}
	result := m.Add(Money{cents: -100}) // would underflow
	if result.Cents() != math.MinInt64 {
		t.Errorf("underflow add: cents = %d, want %d", result.Cents(), math.MinInt64)
	}
}

func TestMoney_Zero(t *testing.T) {
	m := FromDollars(0)
	if m.Cents() != 0 {
		t.Errorf("cents = %d, want 0", m.Cents())
	}
	if m.String() != "$0.00" {
		t.Errorf("String() = %q, want '$0.00'", m.String())
	}
}
