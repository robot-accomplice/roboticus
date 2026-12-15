package wallet

import (
	"fmt"
	"math"
)

// int64FromRoundedFloat converts an already-rounded float64 to int64, refusing any value the
// conversion cannot represent.
//
// THE DEFECT THIS CLOSES (KOP-145 (#382)): Go leaves an out-of-range float-to-int conversion
// implementation-defined, and on arm64 it SATURATES. So a money amount past the int64 ceiling did not
// error, it silently became a different number - observed turning $9.2e16 into exactly MaxInt64
// cents, and turning an amount of 9.3e12 into 9223372036854775807 base units instead of
// 9300000000000000000. On the x402 path that is an EIP-3009 authorization SIGNED for an amount other
// than the one parsed.
//
// The bound has to be >= and the reason is easy to get wrong: float64(math.MaxInt64) is not MaxInt64.
// It is 9223372036854775808, which is 2^63 - one MORE than MaxInt64 - because the true value is not
// representable and rounds up. A guard written as `v > float64(math.MaxInt64)` therefore cannot
// reject 2^63 itself, which is exactly the value that saturates. That was the original guard.
//
// The negative side is not symmetric and correctly uses <: math.MinInt64 is -2^63, which IS exactly
// representable, so -2^63 is a legal result and only values below it are out of range.
//
// Guarded at the SINK rather than at the callers. Both call sites were safe in practice only because
// an upstream treasury cap and a positive-amount check happened to sit in front of them, which means
// the conversions were individually wrong and any new caller of the exported entry points would have
// inherited the defect.
func int64FromRoundedFloat(v float64, what string) (int64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%s is not a finite number: %v", what, v)
	}
	if v >= float64(math.MaxInt64) || v < float64(math.MinInt64) {
		return 0, fmt.Errorf("%s is outside the representable range: %v", what, v)
	}
	return int64(v), nil
}

// usdcDecimalsScale is 10^6: USDC has six decimals by contract, so one dollar is 1e6 base units.
const usdcDecimalsScale = 1e6

// USDCBaseUnits converts a USDC dollar amount to base units, rounding to the nearest unit and
// refusing a value that int64 cannot hold. Every USDC conversion uses it, so a quote, a payment
// and a deposit of the same amount always mean the same number of base units.
func USDCBaseUnits(amount float64) (int64, error) {
	return int64FromRoundedFloat(math.Round(amount*usdcDecimalsScale), "USDC amount in base units")
}
