// Code organization: part of package core, split by responsibility to honor the ~500-line cap.
package core

import (
	"errors"
	"os"
	"strings"

	"github.com/rs/zerolog/log"
)

// The machine-derived passphrase is a LITERAL string with the product name in it,
// so renaming the product renamed the key that opens every keystore already on
// disk. machine-id never changed; the prefix did, and Argon2id over a different
// prefix is a different key.
//
// ADR-0004 accepted "no compatibility shims" on the premise that there was no
// installed base to migrate, and named the cost precisely: "if an install does
// turn up, it breaks silently and completely." An install did turn up. The
// failure surfaced four layers downstream as an upstream provider 401, because
// a keystore that will not open resolves no API key and the request goes out
// unauthenticated, so the error names the provider rather than the cause.
//
// This is the migration that premise said was unnecessary. It is one-way and
// one-time: open with the current derivation, fall back to the pre-rename one,
// and on success re-encrypt under the current one so the fallback is never
// needed again for that file.
// errKeystoreMigrationLostSecrets is the verify-step failure that is NOT a decrypt
// error: the re-encrypted file opens, but with fewer secrets than went into it.
var errKeystoreMigrationLostSecrets = errors.New(
	"keystore: migration verified open but lost secrets; original restored")

const (
	machineKeyPrefix       = "kopos-machine-key:"
	legacyMachineKeyPrefix = "roboticus-machine-key:"
)

// legacyMachinePassphraseFor maps a current machine passphrase onto the
// pre-rename derivation of the SAME machine-id. It returns "" for anything that
// is not a machine-derived passphrase, so an operator-supplied KOPOS_MASTER_KEY
// is never transformed.
func legacyMachinePassphraseFor(passphrase string) string {
	id, ok := strings.CutPrefix(passphrase, machineKeyPrefix)
	if !ok || id == "" {
		return ""
	}
	return legacyMachineKeyPrefix + id
}

// openMachineKeystore opens a keystore with the machine-derived passphrase and,
// only if that fails, retries with the pre-rename derivation and migrates.
//
// explicitKey reports whether the passphrase came from KOPOS_MASTER_KEY. When it
// did, there is no fallback: the operator named the key, and silently trying a
// different one would hide a typo behind a success.
func openMachineKeystore(path, passphrase string, explicitKey bool) (*Keystore, error) {
	ks, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: passphrase})
	if err == nil {
		return ks, nil
	}
	if explicitKey {
		return nil, err
	}

	legacy := legacyMachinePassphraseFor(passphrase)
	if legacy == "" {
		return nil, err
	}

	// Kept so a failed migration can put the file back exactly as it was.
	original, readErr := os.ReadFile(path)
	if readErr != nil || len(original) == 0 {
		return nil, err
	}

	legacyKS, legacyErr := OpenKeystore(KeystoreConfig{Path: path, Passphrase: legacy})
	if legacyErr != nil {
		// Report the CURRENT-derivation failure. The legacy attempt is an
		// internal recovery step; surfacing its error would tell an operator
		// their keystore failed against a passphrase the product no longer uses.
		return nil, err
	}

	log.Warn().Str("keystore", path).Msg(
		"keystore: opened with the pre-rename machine key and is being migrated to the current one; " +
			"this is a one-time repair of a keystore written before the roboticus to kopos rename")

	if err := migrateMachineKeystore(legacyKS, path, passphrase, original); err != nil {
		return nil, err
	}
	return legacyKS, nil
}

// migrateMachineKeystore re-encrypts an opened keystore under newPassphrase and
// PROVES the result decrypts back before accepting it, restoring the original
// bytes if it does not.
//
// The proof is the point. This is the only copy of every secret the agent holds,
// and the wallet migration in this same release shipped the opposite shape: it
// encrypted, overwrote, and announced success without ever checking that what it
// wrote could be read, destroying the key it claimed to protect.
func migrateMachineKeystore(ks *Keystore, path, newPassphrase string, original []byte) error {
	want := ks.Count()

	if err := ks.Rekey(newPassphrase); err != nil {
		return err
	}

	verify, err := OpenKeystore(KeystoreConfig{Path: path, Passphrase: newPassphrase})
	if err == nil && verify.Count() == want {
		log.Info().Str("keystore", path).Int("secrets", want).Msg(
			"keystore: migrated to the current machine key")
		return nil
	}

	if restoreErr := atomicWriteFile(path, original, 0600); restoreErr != nil {
		log.Error().Err(restoreErr).Str("keystore", path).Msg(
			"keystore: migration failed AND the original could not be restored; " +
				"the pre-rename copy is in the error above and must be recovered by hand")
		return restoreErr
	}
	log.Warn().Str("keystore", path).Msg(
		"keystore: migration did not verify; the original file was restored unchanged")
	if err != nil {
		return err
	}
	return errKeystoreMigrationLostSecrets
}
