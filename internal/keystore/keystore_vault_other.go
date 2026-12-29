//go:build !darwin

// Code organization: part of package keystore, split by responsibility to honor the ~500-line cap.
package keystore

// platformMasterKeyVault is nil off macOS: there is no login Keychain, so the machine-id key
// stays in use until a vault exists for the platform.
func platformMasterKeyVault() masterKeyVault { return nil }
