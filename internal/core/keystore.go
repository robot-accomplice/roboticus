package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	stdlog "log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
	"golang.org/x/crypto/argon2"
)

// File format (matches Rust kopos):
//
//	salt(16 bytes) || nonce(12 bytes) || AES-256-GCM ciphertext
//
// KDF: Argon2id with m=65536, t=3, p=1, output=32 bytes.
const (
	saltLen  = 16
	nonceLen = 12
)

// Keystore provides encrypted storage for API keys, tokens, and other secrets.
// The file format is byte-compatible with the Rust kopos keystore:
// Argon2id key derivation + AES-256-GCM encryption with a random salt
// stored in the file header.
//
// Usage:
//
//	ks, err := OpenKeystore(KeystoreConfig{Path: "~/.kopos/keystore.enc"})
//	apiKey, err := ks.Get("openai_api_key")
//	ks.Set("anthropic_api_key", "sk-ant-...")
//	ks.Save()
type Keystore struct {
	mu          sync.RWMutex
	path        string
	passphrase  string // kept for re-encryption on Save with fresh salt
	secrets     map[string]string
	dirty       bool
	audit       *auditLog           // audit trail (nil until first event)
	fingerprint keystoreFingerprint // file fingerprint for change detection
	// envWarned tracks secret names already warned about resolving from the
	// environment instead of the encrypted keystore, so the warning fires once
	// per name rather than on every Get. Lock-free, independent of mu.
	envWarned sync.Map
}

// KeystoreConfig holds keystore initialization options.
type KeystoreConfig struct {
	Path       string // Path to the encrypted keystore file.
	Passphrase string // Master passphrase (or from KOPOS_MASTER_KEY env).
}

// deriveKey uses Argon2id to derive a 32-byte key from a passphrase and salt.
// Parameters match Rust kopos: m=65536 KiB, t=3 iterations, p=1 thread.
func deriveKey(passphrase string, salt []byte) []byte {
	return argon2.IDKey([]byte(passphrase), salt, 3, 65536, 1, 32)
}

// OpenKeystore opens or creates an encrypted keystore.
// If the file doesn't exist, an empty keystore is created in memory.
// Call Save() to persist to disk.
func OpenKeystore(cfg KeystoreConfig) (*Keystore, error) {
	passphrase := cfg.Passphrase
	if passphrase == "" {
		passphrase = os.Getenv("KOPOS_MASTER_KEY")
	}
	if passphrase == "" {
		// No master key — create a read-only keystore that only checks env vars.
		ks := &Keystore{
			path:    cfg.Path,
			secrets: make(map[string]string),
		}
		ks.loadAuditLog()
		return ks, nil
	}

	ks := &Keystore{
		path:       cfg.Path,
		passphrase: passphrase,
		secrets:    make(map[string]string),
	}

	// Try loading existing file.
	if data, err := os.ReadFile(cfg.Path); err == nil && len(data) > 0 {
		if err := ks.decrypt(data); err != nil {
			return nil, fmt.Errorf("keystore: decrypt failed (wrong passphrase?): %w", err)
		}
	}
	ks.loadAuditLog()

	return ks, nil
}

// OpenKeystoreMachine opens the keystore under its master key: KOPOS_MASTER_KEY when set,
// else the random key in the OS vault (macOS login Keychain). A keystore still under the
// machine-id key moves once to the new key (KOP-424). Without a vault (non-macOS) the
// machine-id key at ~/.kopos/machine-id stays in use.
func OpenKeystoreMachine() (*Keystore, error) {
	path := filepath.Join(ConfigDir(), "keystore.enc")
	ks, _, err := openInstanceKeystore(path, machineIDPath(), processMasterKeyVault())
	return ks, err
}

// OpenKeystoreMachineForConfig opens the keystore owned by the runtime
// instance selected by cfg. This is required for isolated hydrated test homes:
// explicit --config must carry secrets with the same instance root instead of
// falling back to the operator's default ~/.kopos keystore.
func OpenKeystoreMachineForConfig(cfg *Config) (*Keystore, error) {
	ks, _, err := OpenKeystoreMachineForConfigWithReport(cfg)
	return ks, err
}

// OpenKeystoreMachineForConfigWithReport is OpenKeystoreMachineForConfig plus what the pre-rename
// migration did on this open. The daemon's boot shows the report, because boot suppresses the
// migration's own log lines.
func OpenKeystoreMachineForConfigWithReport(cfg *Config) (*Keystore, KeystoreMigrationReport, error) {
	instanceDir := InstanceDir(cfg)
	path := filepath.Join(instanceDir, "keystore.enc")
	return openInstanceKeystore(path, filepath.Join(instanceDir, "machine-id"), processMasterKeyVault())
}

// MachinePassphrase reads or creates the machine-id and returns the derived
// passphrase in the format "kopos-machine-key:{hex-id}".
func MachinePassphrase() string {
	idPath := machineIDPath()
	id, err := os.ReadFile(idPath)
	if err == nil {
		trimmed := strings.TrimSpace(string(id))
		if trimmed != "" {
			return machineKeyPrefix + trimmed
		}
	}
	return machineKeyPrefix + createMachineID(idPath)
}

func machineIDPath() string {
	if testDir := os.Getenv("KOPOS_TEST_MACHINE_ID_DIR"); testDir != "" {
		return filepath.Join(testDir, "machine-id")
	}
	return filepath.Join(ConfigDir(), "machine-id")
}

func createMachineID(path string) string {
	var b [32]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		// crypto/rand failure is catastrophic: returning the zeroed buffer would
		// derive a PREDICTABLE keystore passphrase. Fail loud — never degrade to
		// a guessable machine ID.
		panic(fmt.Sprintf("keystore: cannot generate machine ID (no secure randomness): %v", err))
	}
	id := hex.EncodeToString(b[:])
	// Persistence failures are NOT swallowed: if the machine ID does not persist,
	// the next run derives a DIFFERENT passphrase and all stored secrets become
	// unreadable. Surface loudly (the in-memory id still serves this process).
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			log.Error().Err(err).Str("path", path).
				Msg("keystore: failed to create machine-id dir; passphrase will not persist, so stored secrets may be unreadable on the next run")
			return id
		}
	}
	if err := os.WriteFile(path, []byte(id), 0o600); err != nil {
		log.Error().Err(err).Str("path", path).
			Msg("keystore: failed to persist machine-id; passphrase will not persist, so stored secrets may be unreadable on the next run")
	}
	return id
}

// Get retrieves a secret by name. If not found in the keystore,
// falls back to checking the environment variable with the same name.
func (ks *Keystore) Get(name string) (string, error) {
	ks.mu.RLock()
	defer ks.mu.RUnlock()

	if val, ok := ks.secrets[name]; ok {
		return val, nil
	}

	// Fallback to environment variable. This is a weaker path than the encrypted
	// keystore (env vars leak to child processes and process listings), so make
	// it visible — once per name to avoid log spam.
	if val := os.Getenv(name); val != "" {
		if _, warned := ks.envWarned.LoadOrStore(name, true); !warned {
			log.Warn().Str("secret", name).Msg("keystore: resolved secret from environment variable, not the encrypted keystore; store it with `kopos keystore set` for stronger protection")
		}
		return val, nil
	}

	return "", fmt.Errorf("keystore: %q not found", name)
}

// GetOrEmpty retrieves a secret, returning empty string if not found.
func (ks *Keystore) GetOrEmpty(name string) string {
	val, _ := ks.Get(name)
	return val
}

// Set stores a secret. Call Save() to persist.
func (ks *Keystore) Set(name, value string) error {
	if name == "" {
		return fmt.Errorf("keystore: name cannot be empty")
	}
	ks.mu.Lock()
	defer ks.mu.Unlock()
	_, existed := ks.secrets[name]
	ks.secrets[name] = value
	ks.dirty = true
	ks.appendAuditEvent("set", name, map[string]interface{}{"overwrite": existed})
	return nil
}

// Delete removes a secret. Call Save() to persist.
func (ks *Keystore) Delete(name string) error {
	ks.mu.Lock()
	defer ks.mu.Unlock()
	if _, ok := ks.secrets[name]; !ok {
		return fmt.Errorf("keystore: %q not found", name)
	}
	delete(ks.secrets, name)
	ks.dirty = true
	ks.appendAuditEvent("delete", name, nil)
	return nil
}

// List returns all secret names (sorted).
func (ks *Keystore) List() []string {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	names := make([]string, 0, len(ks.secrets))
	for name := range ks.secrets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Save encrypts and writes the keystore to disk.
// Each Save generates a fresh random salt (matching Rust behavior).
func (ks *Keystore) Save() error {
	ks.mu.RLock()
	defer ks.mu.RUnlock()

	if ks.passphrase == "" {
		return fmt.Errorf("keystore: no master key configured (set KOPOS_MASTER_KEY)")
	}
	if ks.path == "" {
		return fmt.Errorf("keystore: no path configured")
	}

	// Serialize secrets to JSON in Rust-compatible format.
	plaintext, err := json.Marshal(keystoreData{Entries: ks.secrets})
	if err != nil {
		return fmt.Errorf("keystore: marshal failed: %w", err)
	}

	// Encrypt with fresh salt + AES-256-GCM.
	ciphertext, err := ks.encrypt(plaintext)
	if err != nil {
		return err
	}

	// Ensure directory exists.
	if dir := filepath.Dir(ks.path); dir != "" {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return fmt.Errorf("keystore: mkdir failed: %w", err)
		}
	}

	// ATOMIC: the keystore holds every secret the agent has. os.WriteFile truncates the live file
	// before writing, so a crash / disk-full / SIGKILL mid-write left a truncated keystore and
	// bricked ALL stored keys at once — unrecoverable, because the plaintext exists nowhere else.
	// atomicWriteFile (temp + fsync + rename) means a reader sees either the complete old
	// keystore or the complete new one. It is the same helper the config writer already uses;
	// the secret store had simply never been routed through it.
	if err := atomicWriteFile(ks.path, ciphertext, 0600); err != nil {
		return fmt.Errorf("keystore: write failed: %w", err)
	}
	ks.dirty = false
	ks.updateFingerprint()
	return nil
}

// IsUnlocked returns true if the keystore was opened with a passphrase
// and can decrypt/encrypt secrets. Matches Rust's is_unlocked() behavior.
func (ks *Keystore) IsUnlocked() bool {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	return ks.passphrase != ""
}

// HasUnsavedChanges returns true if there are changes not yet persisted.
func (ks *Keystore) HasUnsavedChanges() bool {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	return ks.dirty
}

// Count returns the number of stored secrets.
func (ks *Keystore) Count() int {
	ks.mu.RLock()
	defer ks.mu.RUnlock()
	return len(ks.secrets)
}

// Rekey re-encrypts the keystore with a new passphrase and persists it.
func (ks *Keystore) Rekey(newPassphrase string) error {
	if strings.TrimSpace(newPassphrase) == "" {
		return fmt.Errorf("keystore: new passphrase cannot be empty")
	}

	ks.mu.Lock()
	oldPassphrase := ks.passphrase
	ks.passphrase = newPassphrase
	ks.dirty = true
	ks.mu.Unlock()

	if err := ks.Save(); err != nil {
		ks.mu.Lock()
		ks.passphrase = oldPassphrase
		ks.mu.Unlock()
		return err
	}
	return nil
}

// gcmForSalt derives the AES-256 key from the keystore passphrase and the
// given salt (Argon2id, matching deriveKey), then wraps it in an AES-GCM AEAD.
// The derived key is zeroized before returning; the AEAD retains its own
// copy of the key schedule.
func (ks *Keystore) gcmForSalt(salt []byte) (cipher.AEAD, error) {
	key := deriveKey(ks.passphrase, salt)
	defer zeroize(key)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("keystore: cipher init: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("keystore: GCM init: %w", err)
	}
	return gcm, nil
}

// encrypt produces: salt(16) || nonce(12) || AES-256-GCM(ciphertext + tag).
// This matches the Rust kopos keystore file format exactly.
func (ks *Keystore) encrypt(plaintext []byte) ([]byte, error) {
	// Fresh random salt each save.
	salt := make([]byte, saltLen)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, fmt.Errorf("keystore: salt generation: %w", err)
	}

	gcm, err := ks.gcmForSalt(salt)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, nonceLen)
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return nil, fmt.Errorf("keystore: nonce generation: %w", err)
	}

	ct := gcm.Seal(nil, nonce, plaintext, nil)

	// Format: salt || nonce || ciphertext.
	out := make([]byte, 0, saltLen+nonceLen+len(ct))
	out = append(out, salt...)
	out = append(out, nonce...)
	out = append(out, ct...)
	return out, nil
}

// keystoreData matches the Rust serialization wrapper: {"entries": {...}}.
type keystoreData struct {
	Entries map[string]string `json:"entries"`
}

// decrypt parses: salt(16) || nonce(12) || AES-256-GCM ciphertext.
func (ks *Keystore) decrypt(data []byte) error {
	if len(data) < saltLen+nonceLen+1 {
		return fmt.Errorf("ciphertext too short")
	}

	salt := data[:saltLen]
	nonce := data[saltLen : saltLen+nonceLen]
	ciphertext := data[saltLen+nonceLen:]

	gcm, err := ks.gcmForSalt(salt)
	if err != nil {
		return err
	}

	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return err
	}

	// Rust format: {"entries": {"key": "value"}}.
	var wrapped keystoreData
	if err := json.Unmarshal(plaintext, &wrapped); err != nil {
		// Fallback: try flat map for keystores created by Go.
		return json.Unmarshal(plaintext, &ks.secrets)
	}
	ks.secrets = wrapped.Entries
	if ks.secrets == nil {
		ks.secrets = make(map[string]string)
	}
	return nil
}

// ResolveSecret looks up a secret name in the keystore with env var fallback.
// This is the primary API for subsystems that need credentials.
func ResolveSecret(ks *Keystore, name string) string {
	if ks != nil {
		if val, err := ks.Get(name); err == nil {
			return val
		}
	}
	return os.Getenv(name)
}

// --- Save with rollback, and the in-memory snapshot it restores ---
// snapshotSecrets returns a shallow copy of the current secrets map.
// Must be called while holding the read or write lock.
func (ks *Keystore) snapshotSecrets() map[string]string {
	snap := make(map[string]string, len(ks.secrets))
	for k, v := range ks.secrets {
		snap[k] = v
	}
	return snap
}

// rollbackSecrets restores the secrets map from a snapshot.
// Used when Save() fails to prevent in-memory state from diverging from disk.
// Must be called while holding the write lock.
func (ks *Keystore) rollbackSecrets(snapshot map[string]string) {
	ks.secrets = snapshot
}

// SaveWithRollback takes a snapshot before saving and restores it on failure.
// This prevents the case where Set() + Save() fails, leaving the in-memory
// keystore in a state that doesn't match the persisted file.
func (ks *Keystore) SaveWithRollback() error {
	ks.mu.Lock()
	snapshot := ks.snapshotSecrets()
	ks.mu.Unlock()

	err := ks.Save()
	if err != nil {
		ks.mu.Lock()
		ks.rollbackSecrets(snapshot)
		ks.mu.Unlock()
		stdlog.Printf("[keystore] save failed, rolled back in-memory state: %v", err)
	}
	return err
}

// zeroize overwrites a byte slice with zeros to prevent secrets from
// lingering in memory after use. This provides defense-in-depth for
// passphrase material — Go's GC may not immediately reclaim memory.
func zeroize(data []byte) {
	for i := range data {
		data[i] = 0
	}
}
