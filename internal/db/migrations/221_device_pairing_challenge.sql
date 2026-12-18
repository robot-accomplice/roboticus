-- KOP-182: persist a single-use cryptographic challenge nonce and expiry on paired_devices
-- so POST /api/runtime/devices/{id}/verify proves possession of the claimed Ed25519 public key.
ALTER TABLE paired_devices ADD COLUMN challenge_nonce TEXT NOT NULL DEFAULT '';
ALTER TABLE paired_devices ADD COLUMN challenge_expires_at TEXT NOT NULL DEFAULT '';
