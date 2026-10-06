package wallet

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// MigratePlaintextWallet runs UNATTENDED at daemon start (daemon/wallet_poller.go)
// whenever a legacy plaintext wallet file is present. It encrypted `data` -- the raw
// JSON file bytes -- instead of `keyBytes`, the 32-byte secp256k1 scalar, and then
// os.WriteFile'd that over the only copy of the key with no backup.
//
// Every other writer encrypts keyBytes, and the load path called fromBytes on whatever
// decrypted, with no length check. So the migration "succeeded", the GCM tag verified,
// and fromBytes turned ~100 bytes of JSON into an ~800-bit scalar: a DIFFERENT address,
// malformed signatures, and the real key already overwritten. Unrecoverable loss of
// funds custody, reported as success.
//
// This test had no predecessor: internal/wallet had no migrate_test.go at all.
func TestMigratePreservesTheWalletAddress(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "wallet.json")

	// A known key, so the address is a fixed fact rather than whatever we produce.
	keyHex := "4c0883a69102937d6231471b5dbb6204fe512961708279b1a7c1a2ba3f1e0b1f"
	keyBytes, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatalf("decode fixture key: %v", err)
	}
	probe := &Wallet{}
	if err := probe.fromBytes(keyBytes); err != nil {
		t.Fatalf("fixture key rejected: %v", err)
	}
	wantAddress := probe.address

	plain, err := json.Marshal(map[string]any{
		"address":         wantAddress,
		"private_key_hex": keyHex,
		"chain_id":        8453,
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	if err := os.WriteFile(path, plain, 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	res, err := MigratePlaintextWallet(path)
	if err != nil {
		t.Fatalf("MigratePlaintextWallet: %v", err)
	}
	if res == nil || !res.Migrated {
		t.Fatalf("migration did not run on a plaintext wallet: %+v", res)
	}
	if res.Address != wantAddress {
		t.Fatalf("reported address %q != %q", res.Address, wantAddress)
	}

	// THE POINT: reload the migrated file the way the daemon does, and get the SAME key.
	onDisk, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read migrated wallet: %v", err)
	}
	reloaded := &Wallet{cfg: WalletConfig{Path: path, Passphrase: res.Passphrase}}
	if err := reloaded.decrypt(onDisk); err != nil {
		t.Fatalf("the migrated wallet cannot be decrypted back: %v", err)
	}
	if reloaded.address != wantAddress {
		t.Fatalf("MIGRATION DESTROYED THE KEY: reloaded address %q, original %q", reloaded.address, wantAddress)
	}
}

// The class fix: an encrypted payload that is not a 32-byte scalar must fail LOUDLY.
// Accepting any length is what turned a writer bug into silent, permanent key loss --
// JSON decrypted cleanly and became a plausible-looking wallet at the wrong address.
func TestFromBytesRejectsAnythingThatIsNotA32ByteScalar(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
	}{
		{"the JSON payload the migration used to encrypt", []byte(`{"address":"0xabc","private_key_hex":"4c08"}`)},
		{"empty", nil},
		{"31 bytes", make([]byte, 31)},
		{"33 bytes", make([]byte, 33)},
		{"zero scalar", make([]byte, 32)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			w := &Wallet{}
			if err := w.fromBytes(tc.in); err == nil {
				t.Fatalf("fromBytes accepted %s and produced address %q; a wrong payload must not become a valid-looking wallet", tc.name, w.address)
			}
		})
	}
}

// A private key whose leading byte is zero serialises to FEWER than 32 bytes, because
// big.Int.Bytes() returns the minimal big-endian representation. generateAndSave stores
// exactly that, so roughly one wallet in 256 is persisted as 31 bytes or shorter.
//
// The length check added to fromBytes to stop a ~100-byte JSON payload becoming a wallet
// rejected those keys outright, locking the operator out of a wallet that was written
// correctly. CI caught it on the Windows leg, which happened to draw such a key.
//
// The guard must reject what is NOT a key (a payload longer than a scalar, or a scalar
// outside [1, N-1]) without rejecting a short-but-valid one.
func TestShortKeyWithLeadingZeroStillLoads(t *testing.T) {
	// 31 bytes: exactly what Bytes() yields for a key with a zero top byte.
	short := make([]byte, 31)
	short[30] = 0x2a

	w := &Wallet{}
	if err := w.fromBytes(short); err != nil {
		t.Fatalf("a 31-byte key (leading zero stripped by big.Int.Bytes) was rejected: %v", err)
	}
	if w.address == "" {
		t.Fatal("no address derived from a valid short key")
	}
}

// And the property the guard exists for must still hold: a payload longer than a scalar
// is not a key, however readable it looks.
func TestOversizedPayloadIsStillRefused(t *testing.T) {
	w := &Wallet{}
	if err := w.fromBytes([]byte(`{"address":"0xabc","private_key_hex":"4c08","chain_id":8453}`)); err == nil {
		t.Fatal("a JSON payload was accepted as a private key")
	}
}
