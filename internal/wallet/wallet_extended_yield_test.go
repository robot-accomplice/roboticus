package wallet

// Code organization: test file split by responsibility (~500-line cap).

import (
	"encoding/hex"
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// yield.go — helper functions and error paths
// ---------------------------------------------------------------------------

func TestUsdcToWei(t *testing.T) {
	tests := []struct {
		amount float64
		want   int64
	}{
		{1.0, 1_000_000},
		{0.5, 500_000},
		{100.0, 100_000_000},
		{0.001, 1000},
	}
	for _, tt := range tests {
		got := usdcToWei(tt.amount)
		if got.Int64() != tt.want {
			t.Errorf("usdcToWei(%f) = %d, want %d", tt.amount, got.Int64(), tt.want)
		}
	}
}

func TestWeiToUSDC(t *testing.T) {
	tests := []struct {
		wei  *big.Int
		want float64
	}{
		{big.NewInt(1_000_000), 1.0},
		{big.NewInt(500_000), 0.5},
		{nil, 0},
		{big.NewInt(0), 0},
	}
	for _, tt := range tests {
		got := weiToUSDC(tt.wei)
		if math.Abs(got-tt.want) > 0.001 {
			t.Errorf("weiToUSDC(%v) = %f, want %f", tt.wei, got, tt.want)
		}
	}
}

func TestPadAddress(t *testing.T) {
	result := padAddress("0xd8dA6BF26964aF9D7eEd9e03E53415D37aA96045")
	if len(result) != 32 {
		t.Errorf("padAddress length = %d, want 32", len(result))
	}
	// First 12 bytes should be zero.
	for i := 0; i < 12; i++ {
		if result[i] != 0 {
			t.Errorf("byte %d = %x, want 0", i, result[i])
		}
	}
}

func TestPadUint256(t *testing.T) {
	v := big.NewInt(1_000_000)
	result := padUint256(v)
	if len(result) != 32 {
		t.Errorf("padUint256 length = %d, want 32", len(result))
	}
	// Decode back.
	n := new(big.Int).SetBytes(result)
	if n.Cmp(v) != 0 {
		t.Errorf("roundtrip: got %s, want %s", n, v)
	}
}

func TestBuildCalldata(t *testing.T) {
	selector := []byte{0x12, 0x34, 0x56, 0x78}
	arg := make([]byte, 32)
	arg[31] = 0x01

	data := buildCalldata(selector, arg)
	if len(data) != 36 {
		t.Errorf("calldata length = %d, want 36", len(data))
	}
	if hex.EncodeToString(data[:4]) != "12345678" {
		t.Errorf("selector = %x, want 12345678", data[:4])
	}
}

func TestParseUint256(t *testing.T) {
	tests := []struct {
		hex  string
		want int64
	}{
		{"0x3b9aca00", 1_000_000_000},
		{"3b9aca00", 1_000_000_000},
		{"0x0", 0},
		{"0x1", 1},
	}
	for _, tt := range tests {
		n := parseUint256(tt.hex)
		if n.Int64() != tt.want {
			t.Errorf("parseUint256(%q) = %d, want %d", tt.hex, n.Int64(), tt.want)
		}
	}
}

func TestCalculateExcess_NegativeResult(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: true, MinDeposit: 10.0}, nil)
	excess := y.CalculateExcess(50.0, 100.0) // 50 - 100 - 10 = -60 → clamp to 0
	if excess != 0 {
		t.Errorf("excess = %f, want 0", excess)
	}
}

func TestYieldEngine_Deposit_NotEnabled(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: false}, nil)
	_, err := y.Deposit(100.0, "0xagent")
	if err == nil {
		t.Fatal("expected error when not enabled")
	}
}

func TestYieldEngine_Deposit_NoRPCURL(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: true}, nil)
	_, err := y.Deposit(100.0, "0xagent")
	if err == nil {
		t.Fatal("expected error for missing RPC URL")
	}
}

func TestYieldEngine_Deposit_NoPoolAddress(t *testing.T) {
	y := NewYieldEngine(YieldConfig{
		Enabled:     true,
		ChainRPCURL: "http://localhost:8545",
	}, nil)
	_, err := y.Deposit(100.0, "0xagent")
	if err == nil {
		t.Fatal("expected error for missing pool address")
	}
}

func TestYieldEngine_Deposit_DryRun(t *testing.T) {
	y := NewYieldEngine(YieldConfig{
		Enabled:     true,
		ChainRPCURL: "http://localhost:8545",
		PoolAddress: "0xpool",
		USDCAddress: "0xusdc",
		Protocol:    "aave",
	}, nil) // no wallet = dry run
	hash, err := y.Deposit(100.0, "0xagent")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "0x_dryrun_supply_") {
		t.Errorf("expected dry run hash, got %q", hash)
	}
}

func TestYieldEngine_Withdraw_NotEnabled(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: false}, nil)
	_, err := y.Withdraw(50.0, "0xagent")
	if err == nil {
		t.Fatal("expected error when not enabled")
	}
}

func TestYieldEngine_Withdraw_NoRPCURL(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: true}, nil)
	_, err := y.Withdraw(50.0, "0xagent")
	if err == nil {
		t.Fatal("expected error for missing RPC URL")
	}
}

func TestYieldEngine_Withdraw_DryRun(t *testing.T) {
	y := NewYieldEngine(YieldConfig{
		Enabled:     true,
		ChainRPCURL: "http://localhost:8545",
		PoolAddress: "0xpool",
		USDCAddress: "0xusdc",
		Protocol:    "aave",
	}, nil)
	hash, err := y.Withdraw(50.0, "0xagent")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(hash, "0x_dryrun_withdraw_") {
		t.Errorf("expected dry run hash, got %q", hash)
	}
}

func TestYieldEngine_GetATokenBalance_NoRPC(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: true}, nil)
	_, err := y.GetATokenBalance("0xagent")
	if err == nil {
		t.Fatal("expected error for missing RPC URL")
	}
}

func TestYieldEngine_GetATokenBalance_NoATokenAddress(t *testing.T) {
	y := NewYieldEngine(YieldConfig{
		Enabled:     true,
		ChainRPCURL: "http://localhost:8545",
	}, nil)
	_, err := y.GetATokenBalance("0xagent")
	if err == nil {
		t.Fatal("expected error for missing aToken address")
	}
}

func TestYieldEngine_GetATokenBalance_NoWallet(t *testing.T) {
	y := NewYieldEngine(YieldConfig{
		Enabled:       true,
		ChainRPCURL:   "http://localhost:8545",
		ATokenAddress: "0xatoken",
	}, nil)
	bal, err := y.GetATokenBalance("0xagent")
	if err != nil {
		t.Fatal(err)
	}
	if bal != 0 {
		t.Errorf("balance = %f, want 0", bal)
	}
}

func TestYieldEngine_GetATokenBalance_WithWallet(t *testing.T) {
	srv := mockRPCServer(t, func(method string, _ []any) (any, error) {
		if method == "eth_call" {
			// 1 USDC = 1000000 in 32-byte hex
			return "0x00000000000000000000000000000000000000000000000000000000000f4240", nil
		}
		return nil, fmt.Errorf("unexpected")
	})
	defer srv.Close()

	w, _ := NewWallet(WalletConfig{RPCURL: srv.URL})
	y := NewYieldEngine(YieldConfig{
		Enabled:       true,
		ChainRPCURL:   srv.URL,
		ATokenAddress: "0xatoken",
	}, w)
	bal, err := y.GetATokenBalance("0xagent")
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(bal-1.0) > 0.001 {
		t.Errorf("balance = %f, want ~1.0", bal)
	}
}

func TestYieldEngine_ShouldDeposit_Disabled(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: false, MinDeposit: 10.0}, nil)
	if y.ShouldDeposit(50.0) {
		t.Error("should not deposit when disabled")
	}
}

func TestYieldEngine_ShouldWithdraw_Disabled(t *testing.T) {
	y := NewYieldEngine(YieldConfig{Enabled: false, WithdrawalThreshold: 20.0}, nil)
	if y.ShouldWithdraw(10.0) {
		t.Error("should not withdraw when disabled")
	}
}
