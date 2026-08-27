package wallet

import (
	"context"
	"crypto/ecdsa"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"math"
	"math/big"
	"strings"
	"time"

	"golang.org/x/crypto/sha3"
)

var (
	hmacNew   = hmac.New
	sha256New = func() hash.Hash { return sha256.New() }
)

// PaymentRequirements describes what a 402 response demands.
type PaymentRequirements struct {
	Amount    float64 `json:"amount"`
	Recipient string  `json:"recipient"`
	ChainID   int64   `json:"chain_id"`
	Token     string  `json:"token,omitempty"`    // ERC-20 contract address
	Nonce     string  `json:"nonce,omitempty"`    // authorization nonce
	Deadline  int64   `json:"deadline,omitempty"` // unix timestamp
}

// SpendLedger records authorized x402 payments and sums recent spend for the
// treasury budget gates. Implemented by db.X402PaymentsRepository. Declared here
// (consumer-side) so the wallet package does not depend on internal/db.
type SpendLedger interface {
	RecordPayment(ctx context.Context, amountCents int64, recipient string) error
	SumSince(ctx context.Context, since time.Time) (int64, error)
}

// X402Handler manages the x402 payment protocol (EIP-3009 transferWithAuthorization).
// Autonomous payments are gated by a TreasuryPolicy (fail-closed): a handler with
// no policy refuses to pay. The optional ledger feeds the hourly/daily budget
// gates and records each authorized payment (the RCA trail for money movement);
// the optional balanceFn feeds the minimum-reserve gate.
type X402Handler struct {
	wallet    *Wallet
	policy    *TreasuryPolicy
	ledger    SpendLedger
	balanceFn func(ctx context.Context) (Money, error)
}

// NewX402Handler creates an unbound x402 payment handler (no wallet). It cannot
// pay; used for parse-only paths and tests.
func NewX402Handler() *X402Handler {
	return &X402Handler{}
}

// NewX402HandlerWithWallet creates a wallet-bound handler gated by the historical
// $1.00 per-payment rail. It exists so a handler is NEVER ungated; production
// wiring uses NewX402HandlerGated with the operator's configured policy, spend
// ledger, and balance accessor.
func NewX402HandlerWithWallet(w *Wallet) *X402Handler {
	return &X402Handler{
		wallet: w,
		policy: NewTreasuryPolicy(TreasuryConfig{PerPaymentCap: 1.00}),
	}
}

// NewX402HandlerGated creates the production handler: wallet-bound and gated by
// the configured TreasuryPolicy, with a spend ledger (hourly/daily budgets + the
// payment record) and a balance accessor (minimum-reserve floor).
func NewX402HandlerGated(w *Wallet, policy *TreasuryPolicy, ledger SpendLedger, balanceFn func(ctx context.Context) (Money, error)) *X402Handler {
	return &X402Handler{wallet: w, policy: policy, ledger: ledger, balanceFn: balanceFn}
}

// HandlePayment satisfies the llm.PaymentHandler interface. It parses payment
// requirements, enforces the treasury gates (fail-closed), signs the EIP-3009
// authorization, records the authorized spend, and returns the X-Payment header.
func (h *X402Handler) HandlePayment(body []byte) (string, error) {
	reqs, err := h.ParsePaymentRequirements(body)
	if err != nil {
		return "", err
	}
	if h.wallet == nil {
		return "", fmt.Errorf("x402: no wallet configured for payment handler")
	}
	// Fail-closed: never authorize an autonomous payment without a spend policy.
	if h.policy == nil {
		return "", fmt.Errorf("x402: no treasury policy configured; refusing autonomous payment")
	}

	amount, err := MoneyFromDollars(reqs.Amount)
	if err != nil {
		return "", fmt.Errorf("x402: invalid payment amount: %w", err)
	}

	// The PaymentHandler interface carries no context; the gate queries (ledger
	// sum, balance RPC) are short and individually bounded (the balance RPC has
	// its own timeout), so a background context is acceptable here.
	ctx := context.Background()

	// Serialize check -> authorize -> record for this wallet. Without it, two concurrent
	// authorizations both read the same pre-update ledger totals, both pass the hourly/daily gates,
	// and together exceed the cap -- the exact hazard the fail-closed policy check above claims to
	// prevent, and one the ledger cannot catch afterwards because the money is already authorized.
	// See spend_serialization.go for what this lock does and does not cover. (KOP-102 (#336))
	release := lockWalletSpend(h.wallet.Address())
	defer release()

	if err := h.checkBudget(ctx, amount); err != nil {
		return "", err
	}

	header, err := h.Handle402(body, h.wallet)
	if err != nil {
		return "", err
	}

	// Record at authorization (conservative budget accounting). A ledger write
	// failure fails the payment: untracked spend would blind the budget gate.
	if h.ledger != nil {
		if err := h.ledger.RecordPayment(ctx, amount.Cents(), reqs.Recipient); err != nil {
			return "", fmt.Errorf("x402: failed to record authorized payment in spend ledger: %w", err)
		}
	}
	return header, nil
}

// checkBudget runs the treasury gates in order: per-payment cap (always), then
// hourly and daily budgets (when a ledger is present), then the minimum-reserve
// floor (when a balance accessor is present). Any failure rejects the payment.
func (h *X402Handler) checkBudget(ctx context.Context, amount Money) error {
	if err := h.policy.CheckPerPayment(amount); err != nil {
		return err
	}
	if h.ledger != nil {
		now := time.Now()
		hourCents, err := h.ledger.SumSince(ctx, now.Add(-time.Hour))
		if err != nil {
			return fmt.Errorf("x402: spend-ledger hourly query failed: %w", err)
		}
		if err := h.policy.CheckHourlyLimit(MoneyFromCents(hourCents), amount); err != nil {
			return err
		}
		dayCents, err := h.ledger.SumSince(ctx, now.Add(-24*time.Hour))
		if err != nil {
			return fmt.Errorf("x402: spend-ledger daily query failed: %w", err)
		}
		if err := h.policy.CheckDailyLimit(MoneyFromCents(dayCents), amount); err != nil {
			return err
		}
	}
	if h.balanceFn != nil {
		balance, err := h.balanceFn(ctx)
		if err != nil {
			return fmt.Errorf("x402: balance check failed: %w", err)
		}
		if err := h.policy.CheckMinimumReserve(balance.Sub(amount)); err != nil {
			return err
		}
	}
	return nil
}

// ParsePaymentRequirements extracts payment requirements from a 402 response body.
func (h *X402Handler) ParsePaymentRequirements(body []byte) (*PaymentRequirements, error) {
	var reqs PaymentRequirements
	if err := json.Unmarshal(body, &reqs); err != nil {
		return nil, fmt.Errorf("x402: parse requirements: %w", err)
	}
	if reqs.Amount <= 0 {
		return nil, fmt.Errorf("x402: invalid amount: %f", reqs.Amount)
	}
	// NEVER SIGN VALUE THE LEDGER CANNOT ACCOUNT FOR.
	//
	// The gate quantizes to CENTS (MoneyFromDollars rounds dollars*100) while the signature
	// carries USDC's SIX decimals (amount*1e6). Below half a cent the two disagree
	// completely: $0.004 accounted as 0, signed as 4000 base units of real, irreversible
	// on-chain value. At zero the per-payment cap passes, the hourly and daily totals add
	// nothing and never move off zero however many payments occur, the reserve check is
	// handed balance.Sub(0), and RecordPayment writes $0.00 into the trail that exists to
	// make money movement auditable. That is unbounded autonomous spend reporting as free.
	//
	// Refused at parse, before any policy check or signature, because every downstream
	// guard is denominated in the units that lose the value.
	if accountable, err := MoneyFromDollars(reqs.Amount); err != nil || accountable.Cents() == 0 {
		return nil, fmt.Errorf("x402: amount %v is below the one-cent accounting resolution; "+
			"it would be signed for %v token base units while every treasury cap and the spend "+
			"ledger recorded zero", reqs.Amount, math.Round(reqs.Amount*1e6))
	}
	if reqs.Recipient == "" {
		return nil, fmt.Errorf("x402: missing recipient")
	}
	return &reqs, nil
}

// Handle402 processes a 402 response by signing an EIP-3009 transferWithAuthorization.
// Returns the x402 payment header value.
func (h *X402Handler) Handle402(body []byte, w *Wallet) (string, error) {
	reqs, err := h.ParsePaymentRequirements(body)
	if err != nil {
		return "", err
	}

	if w.privateKey == nil {
		return "", fmt.Errorf("x402: wallet private key not loaded")
	}

	// Build EIP-712 typed data for transferWithAuthorization (EIP-3009).
	deadline := reqs.Deadline
	if deadline == 0 {
		deadline = time.Now().Add(5 * time.Minute).Unix()
	}

	// Convert amount to token base units (6 decimals for USDC). Round rather than
	// truncate so float representation error can't silently drop sub-unit value.
	// The signed authorization must carry the amount that was PARSED. An unguarded conversion here
	// saturated instead of failing, so an out-of-range amount would be signed for a different value
	// than the payment requirements stated (KOP-145 (#382)).
	baseUnits, err := int64FromRoundedFloat(math.Round(reqs.Amount*1e6), "payment amount in base units")
	if err != nil {
		return "", err
	}
	amountWei := new(big.Int)
	amountWei.SetInt64(baseUnits)

	nonce, err := resolveX402Nonce(reqs.Nonce)
	if err != nil {
		return "", err
	}

	auth := EIP3009Authorization{
		Token:       reqs.Token,
		From:        w.address,
		To:          reqs.Recipient,
		Value:       amountWei,
		ValidAfter:  0,
		ValidBefore: deadline,
		Nonce:       nonce,
		ChainID:     reqs.ChainID,
	}

	// Sign the EIP-3009 authorization with the wallet's private key.
	sig, err := w.SignEIP3009TransferWithAuthorization(auth)
	if err != nil {
		return "", fmt.Errorf("x402: signing failed: %w", err)
	}

	return h.BuildPaymentHeader(reqs.Amount, reqs.Recipient, hex.EncodeToString(sig)), nil
}

// BuildPaymentHeader formats the x402 payment header.
// resolveX402Nonce returns the 32-byte EIP-3009 authorization nonce. The nonce
// is the replay-protection primitive: a fixed/zero nonce makes every
// authorization collide (the second on-chain use reverts) and is predictable.
// A server-provided nonce is used only if it is a valid 32-byte hex value; a
// malformed one is rejected (never silently zeroed); an absent one yields a
// fresh random nonce.
func resolveX402Nonce(provided string) ([]byte, error) {
	nonce := make([]byte, 32)
	if provided != "" {
		decoded, err := hex.DecodeString(strings.TrimPrefix(provided, "0x"))
		if err != nil || len(decoded) != 32 {
			return nil, fmt.Errorf("x402: server nonce must be 32 hex-encoded bytes, got %q", provided)
		}
		copy(nonce, decoded)
		return nonce, nil
	}
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("x402: generate authorization nonce: %w", err)
	}
	return nonce, nil
}

func (h *X402Handler) BuildPaymentHeader(amount float64, recipient, auth string) string {
	return fmt.Sprintf("x402 amount=%.6f recipient=%s auth=%s", amount, recipient, auth)
}

// eip712DomainSeparator computes the domain separator for a token contract.
func eip712DomainSeparator(tokenAddress string, chainID int64) []byte {
	typeHash := keccak256([]byte("EIP712Domain(string name,string version,uint256 chainId,address verifyingContract)"))
	name := keccak256([]byte("USD Coin"))
	version := keccak256([]byte("2"))
	chain := uint256ToBytes32(big.NewInt(chainID))
	contract := addressToBytes32(tokenAddress)

	data := append(typeHash, name...)
	data = append(data, version...)
	data = append(data, chain...)
	data = append(data, contract...)
	return keccak256(data)
}

// keccak256 computes the Keccak-256 hash.
func keccak256(data []byte) []byte {
	h := sha3.NewLegacyKeccak256()
	h.Write(data)
	return h.Sum(nil)
}

// addressToBytes32 converts a hex address to a 32-byte left-padded representation.
func addressToBytes32(addr string) []byte {
	addr = trimHexPrefix(addr)
	b, _ := hex.DecodeString(addr)
	result := make([]byte, 32)
	copy(result[32-len(b):], b)
	return result
}

// uint256ToBytes32 converts a big.Int to a 32-byte big-endian representation.
func uint256ToBytes32(v *big.Int) []byte {
	result := make([]byte, 32)
	b := v.Bytes()
	copy(result[32-len(b):], b)
	return result
}

func trimHexPrefix(s string) string {
	if len(s) >= 2 && s[:2] == "0x" {
		return s[2:]
	}
	return s
}

// signDigest signs a 32-byte digest with deterministic ECDSA (RFC 6979),
// returning the 65-byte Ethereum signature (r || s || v).
func signDigest(key *ecdsa.PrivateKey, digest []byte) ([]byte, error) {
	// Generate deterministic k per RFC 6979 using HMAC-SHA256.
	k := rfc6979K(key, digest)

	curve := key.Curve
	N := curve.Params().N
	halfN := new(big.Int).Rsh(N, 1)

	// Compute R = k*G, r = R.x mod N.
	rx, ry, err := func() (*big.Int, *big.Int, error) {
		x, y := curve.ScalarBaseMult(k.Bytes()) //nolint:staticcheck // legacy crypto API migration is tracked in the roadmap
		if x.Sign() == 0 && y.Sign() == 0 {
			return nil, nil, fmt.Errorf("invalid k: point at infinity")
		}
		return x, y, nil
	}()
	if err != nil {
		return nil, err
	}

	r := new(big.Int).Mod(rx, N)
	if r.Sign() == 0 {
		return nil, fmt.Errorf("r is zero")
	}

	// Compute s = k^-1 * (hash + r*d) mod N.
	kInv := new(big.Int).ModInverse(k, N)
	e := new(big.Int).SetBytes(digest)
	s := new(big.Int).Mul(r, key.D) //nolint:staticcheck // legacy crypto API migration is tracked in the roadmap
	s.Add(s, e)
	s.Mul(s, kInv)
	s.Mod(s, N)
	if s.Sign() == 0 {
		return nil, fmt.Errorf("s is zero")
	}

	// Ethereum enforces low-s (EIP-2): if s > N/2, flip to N-s.
	if s.Cmp(halfN) > 0 {
		s.Sub(N, s)
	}

	// Recovery ID: v = 27 + (R.y parity), adjusted if s was flipped.
	v := byte(27)
	if ry.Bit(0) == 1 {
		v = 28
	}

	sig := make([]byte, 65)
	rB := r.Bytes()
	sB := s.Bytes()
	copy(sig[32-len(rB):32], rB)
	copy(sig[64-len(sB):64], sB)
	sig[64] = v
	return sig, nil
}

// rfc6979K generates a deterministic k value per RFC 6979 using HMAC-SHA256.
func rfc6979K(key *ecdsa.PrivateKey, hash []byte) *big.Int {
	q := key.Curve.Params().N
	x := key.D.Bytes() //nolint:staticcheck // legacy crypto API migration is tracked in the roadmap

	// Pad private key to curve byte length.
	qLen := (q.BitLen() + 7) / 8
	if len(x) < qLen {
		padded := make([]byte, qLen)
		copy(padded[qLen-len(x):], x)
		x = padded
	}

	// Step a: h1 = hash (already provided).
	// Step b: V = 0x01 * 32.
	v := make([]byte, 32)
	for i := range v {
		v[i] = 0x01
	}
	// Step c: K = 0x00 * 32.
	kk := make([]byte, 32)

	// Step d: K = HMAC(K, V || 0x00 || x || h1).
	kk = hmacSHA256(kk, append(append(append(v, 0x00), x...), hash...))
	// Step e: V = HMAC(K, V).
	v = hmacSHA256(kk, v)
	// Step f: K = HMAC(K, V || 0x01 || x || h1).
	kk = hmacSHA256(kk, append(append(append(v, 0x01), x...), hash...))
	// Step g: V = HMAC(K, V).
	v = hmacSHA256(kk, v)

	// Step h: generate k.
	for {
		v = hmacSHA256(kk, v)
		k := new(big.Int).SetBytes(v)
		if k.Sign() > 0 && k.Cmp(q) < 0 {
			return k
		}
		kk = hmacSHA256(kk, append(v, 0x00))
		v = hmacSHA256(kk, v)
	}
}

// hmacSHA256 computes HMAC-SHA256.
func hmacSHA256(key, data []byte) []byte {
	h := hmacNew(sha256New, key)
	h.Write(data)
	return h.Sum(nil)
}
