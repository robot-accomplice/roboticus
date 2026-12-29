package db

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"
)

// DeviceIdentityPrivateKeySecret is the encrypted keystore entry holding the
// daemon's Ed25519 device identity private key (KOP-182). Never persisted in
// cleartext SQLite tables.
const DeviceIdentityPrivateKeySecret = "device.identity.private_key"

// DevicePairingChallengeTTL bounds how long a pairing challenge nonce remains valid.
const DevicePairingChallengeTTL = 10 * time.Minute

var (
	// ErrKeystoreUnavailable is returned when device identity key creation or migration
	// requires an unlocked encrypted keystore.
	ErrKeystoreUnavailable = errors.New("unlocked keystore required for device identity private key")
	// ErrInvalidDevicePublicKey is returned when a paired device public key is not a valid
	// 32-byte hex-encoded Ed25519 public key.
	ErrInvalidDevicePublicKey = errors.New("public_key_hex must be a 64-character hex-encoded Ed25519 public key")
	// ErrPairedDeviceNotFound is returned when verifying a device ID that is not paired.
	ErrPairedDeviceNotFound = errors.New("paired device not found")
	// ErrDeviceChallengeMissingOrExpired is returned when a device has no active pairing challenge.
	ErrDeviceChallengeMissingOrExpired = errors.New("device pairing challenge is missing or expired")
	// ErrDeviceSignatureInvalid is returned when the Ed25519 challenge signature fails verification.
	ErrDeviceSignatureInvalid = errors.New("invalid Ed25519 challenge signature")
)

// DeviceKeystore is the minimal encrypted secret store contract used for daemon
// device identity keys (*keystore.Keystore satisfies it).
type DeviceKeystore interface {
	Get(name string) (string, error)
	Set(name, value string) error
	Save() error
	IsUnlocked() bool
}

// RuntimeRepository handles runtime identity and device persistence.
type RuntimeRepository struct {
	q Querier
}

// NewRuntimeRepository creates a runtime repository.
func NewRuntimeRepository(q Querier) *RuntimeRepository {
	return &RuntimeRepository{q: q}
}

// ReadDeviceIdentity reads the persisted public device identity without creating
// new key material as a side effect of a GET request. If a legacy cleartext
// device_private_key row exists in the identity table and ks is unlocked, it is
// migrated into ks and deleted from SQLite.
func (r *RuntimeRepository) ReadDeviceIdentity(ctx context.Context, ks DeviceKeystore) (deviceID, publicKeyHex, fingerprint string, ok bool, err error) {
	var existing string
	row := r.q.QueryRowContext(ctx, `SELECT value FROM identity WHERE key = 'device_id'`)
	if scanErr := row.Scan(&existing); scanErr != nil {
		if errors.Is(scanErr, sql.ErrNoRows) {
			return "", "", "", false, nil
		}
		return "", "", "", false, scanErr
	}
	if existing == "" {
		return "", "", "", false, nil
	}
	row2 := r.q.QueryRowContext(ctx, `SELECT value FROM identity WHERE key = 'device_public_key'`)
	if err := row2.Scan(&publicKeyHex); err != nil {
		return "", "", "", false, fmt.Errorf("device_id exists but public key missing: %w", err)
	}
	pubBytes, decErr := hex.DecodeString(publicKeyHex)
	if decErr != nil {
		return "", "", "", false, fmt.Errorf("invalid public key hex: %w", decErr)
	}
	if ks != nil && ks.IsUnlocked() {
		if migErr := r.migrateLegacyCleartextPrivateKey(ctx, ks); migErr != nil {
			return "", "", "", false, migErr
		}
	}
	hash := sha256.Sum256(pubBytes)
	return existing, publicKeyHex, hex.EncodeToString(hash[:]), true, nil
}

// migrateLegacyCleartextPrivateKey moves any pre-KOP-182 cleartext device_private_key
// from SQLite's identity table into the encrypted keystore and deletes the SQLite row.
func (r *RuntimeRepository) migrateLegacyCleartextPrivateKey(ctx context.Context, ks DeviceKeystore) error {
	var legacyPriv string
	err := r.q.QueryRowContext(ctx, `SELECT value FROM identity WHERE key = 'device_private_key'`).Scan(&legacyPriv)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read legacy device private key: %w", err)
	}
	if strings.TrimSpace(legacyPriv) != "" {
		if existing, getErr := ks.Get(DeviceIdentityPrivateKeySecret); getErr != nil || strings.TrimSpace(existing) == "" {
			if err := ks.Set(DeviceIdentityPrivateKeySecret, legacyPriv); err != nil {
				return fmt.Errorf("store migrated device private key in keystore: %w", err)
			}
			if err := ks.Save(); err != nil {
				return fmt.Errorf("save migrated device private key in keystore: %w", err)
			}
		}
	}
	if _, err := r.q.ExecContext(ctx, `DELETE FROM identity WHERE key = 'device_private_key'`); err != nil {
		return fmt.Errorf("delete legacy cleartext device private key: %w", err)
	}
	return nil
}

// GetOrCreateDeviceIdentity returns the persistent device identity, creating a new
// Ed25519 keypair on first call with the private key stored exclusively in the
// encrypted keystore (never in cleartext SQLite).
func (r *RuntimeRepository) GetOrCreateDeviceIdentity(ctx context.Context, ks DeviceKeystore) (string, string, string, error) {
	if id, pub, fp, ok, err := r.ReadDeviceIdentity(ctx, ks); err != nil {
		return "", "", "", err
	} else if ok {
		return id, pub, fp, nil
	}
	if ks == nil || !ks.IsUnlocked() {
		return "", "", "", ErrKeystoreUnavailable
	}

	pub, priv, genErr := ed25519.GenerateKey(rand.Reader)
	if genErr != nil {
		return "", "", "", fmt.Errorf("generate ed25519 keypair: %w", genErr)
	}

	hash := sha256.Sum256([]byte(pub))
	deviceID := fmt.Sprintf("dev-%s", hex.EncodeToString(hash[:8]))
	publicKeyHex := hex.EncodeToString([]byte(pub))
	privateKeyHex := hex.EncodeToString([]byte(priv))
	fingerprint := hex.EncodeToString(hash[:])

	if err := ks.Set(DeviceIdentityPrivateKeySecret, privateKeyHex); err != nil {
		return "", "", "", fmt.Errorf("store device private key in keystore: %w", err)
	}
	if err := ks.Save(); err != nil {
		return "", "", "", fmt.Errorf("save device private key in keystore: %w", err)
	}

	for _, kv := range [][2]string{
		{"device_id", deviceID},
		{"device_public_key", publicKeyHex},
	} {
		if err := r.SetIdentity(ctx, kv[0], kv[1]); err != nil {
			return "", "", "", fmt.Errorf("persist identity key %q: %w", kv[0], err)
		}
	}

	return deviceID, publicKeyHex, fingerprint, nil
}

// SetIdentity upserts a key-value pair in the identity table.
func (r *RuntimeRepository) SetIdentity(ctx context.Context, key, value string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO identity (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		key, value)
	return err
}

// PairDevice validates an Ed25519 public key, registers or updates a paired device
// in pending state, and issues a single-use cryptographic challenge nonce.
func (r *RuntimeRepository) PairDevice(ctx context.Context, id, publicKeyHex, deviceName string) (challengeNonce, expiresAt string, err error) {
	pubBytes, decErr := hex.DecodeString(strings.TrimSpace(publicKeyHex))
	if decErr != nil || len(pubBytes) != ed25519.PublicKeySize {
		return "", "", ErrInvalidDevicePublicKey
	}
	canonicalPub := hex.EncodeToString(pubBytes)

	var nonceBytes [32]byte
	if _, err := rand.Read(nonceBytes[:]); err != nil {
		return "", "", fmt.Errorf("generate pairing challenge nonce: %w", err)
	}
	challengeNonce = hex.EncodeToString(nonceBytes[:])
	expiresAt = time.Now().UTC().Add(DevicePairingChallengeTTL).Format(time.RFC3339)

	_, err = r.q.ExecContext(ctx,
		`INSERT INTO paired_devices (id, public_key_hex, device_name, state, challenge_nonce, challenge_expires_at, paired_at, last_seen)
		 VALUES (?, ?, ?, 'pending', ?, ?, datetime('now'), datetime('now'))
		 ON CONFLICT(id) DO UPDATE SET
		   public_key_hex = excluded.public_key_hex,
		   device_name = excluded.device_name,
		   state = 'pending',
		   verified_at = NULL,
		   challenge_nonce = excluded.challenge_nonce,
		   challenge_expires_at = excluded.challenge_expires_at,
		   last_seen = datetime('now')`,
		id, canonicalPub, deviceName, challengeNonce, expiresAt)
	if err != nil {
		return "", "", err
	}
	return challengeNonce, expiresAt, nil
}

// VerifyPairedDevice verifies an Ed25519 signature over the active pairing
// challenge nonce, transitions the device to verified state, and clears the
// single-use challenge nonce to prevent replay.
func (r *RuntimeRepository) VerifyPairedDevice(ctx context.Context, id, signatureHex string) error {
	sigBytes, decErr := hex.DecodeString(strings.TrimSpace(signatureHex))
	if decErr != nil || len(sigBytes) != ed25519.SignatureSize {
		return ErrDeviceSignatureInvalid
	}

	var pubHex, challengeNonce, challengeExpiresAt string
	err := r.q.QueryRowContext(ctx,
		`SELECT public_key_hex, COALESCE(challenge_nonce, ''), COALESCE(challenge_expires_at, '')
		 FROM paired_devices
		 WHERE id = ?`, id).Scan(&pubHex, &challengeNonce, &challengeExpiresAt)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrPairedDeviceNotFound
	}
	if err != nil {
		return err
	}
	if challengeNonce == "" || challengeExpiresAt == "" {
		return ErrDeviceChallengeMissingOrExpired
	}
	expTime, parseErr := time.Parse(time.RFC3339, challengeExpiresAt)
	if parseErr != nil || time.Now().UTC().After(expTime) {
		return ErrDeviceChallengeMissingOrExpired
	}

	pubBytes, pubErr := hex.DecodeString(strings.TrimSpace(pubHex))
	if pubErr != nil || len(pubBytes) != ed25519.PublicKeySize {
		return ErrInvalidDevicePublicKey
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(challengeNonce), sigBytes) {
		return ErrDeviceSignatureInvalid
	}

	_, err = r.q.ExecContext(ctx,
		`UPDATE paired_devices
		 SET state = 'verified',
		     verified_at = datetime('now'),
		     challenge_nonce = '',
		     challenge_expires_at = '',
		     last_seen = datetime('now')
		 WHERE id = ?`, id)
	return err
}

// UnpairDevice removes a paired device by ID.
func (r *RuntimeRepository) UnpairDevice(ctx context.Context, id string) (int64, error) {
	res, err := r.q.ExecContext(ctx, `DELETE FROM paired_devices WHERE id = ?`, id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// UpsertDiscoveredAgent registers or updates a discovered agent. It never writes trust_score: an agent
// cannot set its own trust, so a new row takes the schema default and a re-register keeps the stored value.
func (r *RuntimeRepository) UpsertDiscoveredAgent(ctx context.Context, id, did, agentCardJSON, capabilities, endpointURL string) error {
	_, err := r.q.ExecContext(ctx,
		`INSERT INTO discovered_agents (id, did, agent_card_json, capabilities, endpoint_url)
		 VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(did) DO UPDATE SET
		   agent_card_json = excluded.agent_card_json,
		   capabilities = excluded.capabilities,
		   endpoint_url = excluded.endpoint_url`,
		id, did, agentCardJSON, capabilities, endpointURL)
	return err
}

// VerifyDiscoveredAgent marks a discovered agent as verified.
func (r *RuntimeRepository) VerifyDiscoveredAgent(ctx context.Context, id string) error {
	_, err := r.q.ExecContext(ctx,
		`UPDATE discovered_agents SET last_verified_at = datetime('now') WHERE id = ?`, id)
	return err
}
