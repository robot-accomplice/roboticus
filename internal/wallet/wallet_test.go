package wallet

import (
	"testing"
)

func TestWallet_Generate(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if w.Address() == "" {
		t.Fatal("address should not be empty")
	}
	if w.Address()[:2] != "0x" {
		t.Error("address should start with 0x")
	}
	if len(w.Address()) != 42 { // 0x + 40 hex chars
		t.Errorf("address length should be 42, got %d", len(w.Address()))
	}
}

func TestMoney(t *testing.T) {
	m := FromDollars(10.50)
	if m.Cents() != 1050 {
		t.Errorf("expected 1050 cents, got %d", m.Cents())
	}
	if m.Dollars() != 10.50 {
		t.Errorf("expected $10.50, got $%.2f", m.Dollars())
	}
	if m.String() != "$10.50" {
		t.Errorf("expected '$10.50', got %q", m.String())
	}

	sum := m.Add(FromDollars(5.25))
	if sum.Cents() != 1575 {
		t.Errorf("expected 1575 cents, got %d", sum.Cents())
	}

	diff := m.Sub(FromDollars(3.00))
	if diff.Cents() != 750 {
		t.Errorf("expected 750 cents, got %d", diff.Cents())
	}
}

func TestTreasuryPolicy(t *testing.T) {
	p := NewTreasuryPolicy(TreasuryConfig{
		PerPaymentCap:       100.0,
		HourlyTransferLimit: 500.0,
		DailyTransferLimit:  1000.0,
		MinimumReserve:      50.0,
	})

	// Within cap.
	if err := p.CheckPerPayment(MoneyFromCents(5000)); err != nil {
		t.Errorf("should allow: %v", err)
	}

	// Exceeds cap.
	if err := p.CheckPerPayment(MoneyFromCents(15000)); err == nil {
		t.Error("should reject payment above cap")
	}

	// Hourly limit.
	if err := p.CheckHourlyLimit(MoneyFromCents(40000), MoneyFromCents(15000)); err == nil {
		t.Error("should reject hourly limit breach")
	}

	// Reserve check.
	if err := p.CheckMinimumReserve(MoneyFromCents(3000)); err == nil {
		t.Error("should reject below minimum reserve")
	}
	if err := p.CheckMinimumReserve(MoneyFromCents(10000)); err != nil {
		t.Errorf("should allow above reserve: %v", err)
	}
}

func TestValidateAddress(t *testing.T) {
	tests := []struct {
		addr    string
		wantErr bool
	}{
		{"0x742d35Cc6634C0532925a3b844Bc9e7595f2bD18", false},
		{"0x0000000000000000000000000000000000000000", false},
		{"0xABCDEF1234567890ABCDEF1234567890ABCDEF12", false},
		{"", true},      // too short
		{"0x123", true}, // too short
		{"742d35Cc6634C0532925a3b844Bc9e7595f2bD18", true},    // no 0x prefix
		{"0xGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGGG", true},  // non-hex chars
		{"0x742d35Cc6634C0532925a3b844Bc9e7595f2bD1", true},   // 41 chars (too short)
		{"0x742d35Cc6634C0532925a3b844Bc9e7595f2bD18a", true}, // 43 chars (too long)
	}
	for _, tc := range tests {
		err := ValidateAddress(tc.addr)
		if (err != nil) != tc.wantErr {
			t.Errorf("ValidateAddress(%q) error = %v, wantErr = %v", tc.addr, err, tc.wantErr)
		}
	}
}

func TestWallet_NewWallet_Defaults(t *testing.T) {
	w, err := NewWallet(WalletConfig{})
	if err != nil {
		t.Fatalf("new: %v", err)
	}
	if w == nil {
		t.Fatal("nil")
	}
}

func TestWallet_Address_Generated(t *testing.T) {
	w, _ := NewWallet(WalletConfig{})
	addr := w.Address()
	if addr == "" {
		t.Error("should generate address")
	}
	if len(addr) < 10 {
		t.Errorf("address too short: %s", addr)
	}
}
