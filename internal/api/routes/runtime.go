package routes

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
	"roboticus/internal/keystore"
)

func deviceKeystoreOrNil(ks *keystore.Keystore) db.DeviceKeystore {
	if ks == nil {
		return nil
	}
	return ks
}

// GetRuntimeInFlight returns active in-flight turns so operators and `roboticus daemon inflight`
// can inspect running work before triggering a restart (KOP-397).
func GetRuntimeInFlight(listFn func() []map[string]any) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		turns := []map[string]any{}
		if listFn != nil {
			if active := listFn(); active != nil {
				turns = active
			}
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"count": len(turns),
			"turns": turns,
		})
	}
}

// GetRuntimeSurfaces returns the registered runtime surfaces (agent capabilities).
func GetRuntimeSurfaces() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		surfaces := []map[string]any{
			{"name": "chat", "description": "Multi-channel conversational interface"},
			{"name": "tool-use", "description": "Function calling and tool execution"},
			{"name": "memory", "description": "Five-tier memory architecture"},
			{"name": "scheduling", "description": "Cron-based task scheduling"},
			{"name": "delegation", "description": "Multi-agent delegation support"},
			{"name": "a2a", "description": "Agent-to-agent protocol"},
		}
		writeJSON(w, http.StatusOK, map[string]any{"surfaces": surfaces})
	}
}

// GetRuntimeDiscovery lists discovered agents from the database.
func GetRuntimeDiscovery(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.NewRouteQueries(store).ListDiscoveredAgentsFull(r.Context(), 100)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query discovered agents")
			return
		}
		defer func() { _ = rows.Close() }()

		var agents []map[string]any
		for rows.Next() {
			var id, did, cardJSON, endpoint, createdAt string
			var capabilities, lastVerified *string
			var trustScore float64
			if err := rows.Scan(&id, &did, &cardJSON, &capabilities, &endpoint, &trustScore, &lastVerified, &createdAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read discovered agent row")
				return
			}
			agent := map[string]any{
				"id":           id,
				"did":          did,
				"endpoint_url": endpoint,
				"trust_score":  trustScore,
				"created_at":   createdAt,
			}
			if capabilities != nil {
				agent["capabilities"] = *capabilities
			}
			if lastVerified != nil {
				agent["last_verified_at"] = *lastVerified
			}
			// Parse agent card JSON.
			var card map[string]any
			if json.Unmarshal([]byte(cardJSON), &card) == nil {
				agent["agent_card"] = card
			}
			agents = append(agents, agent)
		}

		if agents == nil {
			agents = []map[string]any{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"agents": agents})
	}
}

// RegisterDiscoveredAgent registers a new discovered agent.
func RegisterDiscoveredAgent(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DID          string `json:"did"`
			AgentCard    any    `json:"agent_card"`
			Capabilities string `json:"capabilities"`
			EndpointURL  string `json:"endpoint_url"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		if body.DID == "" || body.EndpointURL == "" {
			writeError(w, http.StatusBadRequest, "did and endpoint_url are required")
			return
		}

		cardJSON, _ := json.Marshal(body.AgentCard)

		id := db.NewID()
		rtRepo := db.NewRuntimeRepository(store)
		if err := rtRepo.UpsertDiscoveredAgent(r.Context(), id, body.DID, string(cardJSON), body.Capabilities, body.EndpointURL); err != nil {
			log.Warn().Err(err).Msg("runtime: failed to register agent")
			writeError(w, http.StatusInternalServerError, "failed to register agent")
			return
		}

		writeJSON(w, http.StatusCreated, map[string]any{"id": id, "did": body.DID})
	}
}

// VerifyDiscoveredAgent marks a discovered agent as verified.
func VerifyDiscoveredAgent(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		rtRepo := db.NewRuntimeRepository(store)
		if err := rtRepo.VerifyDiscoveredAgent(r.Context(), id); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to verify discovered agent")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "id": id})
	}
}

// GetRuntimeDevices lists paired devices and returns the daemon's existing
// public device identity without creating new key material as a side effect of GET.
func GetRuntimeDevices(store *db.Store, ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := db.NewRouteQueries(store).ListPairedDevicesFull(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to query paired devices")
			return
		}
		defer func() { _ = rows.Close() }()

		devices := make([]map[string]any, 0)
		for rows.Next() {
			var id, deviceName, state, pairedAt, lastSeen string
			var verifiedAt *string
			if err := rows.Scan(&id, &deviceName, &state, &pairedAt, &verifiedAt, &lastSeen); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read paired device row")
				return
			}
			device := map[string]any{
				"id":          id,
				"device_id":   id,
				"device_name": deviceName,
				"state":       state,
				"paired_at":   pairedAt,
				"last_seen":   lastSeen,
			}
			if verifiedAt != nil {
				device["verified_at"] = *verifiedAt
			}
			devices = append(devices, device)
		}
		if devices == nil {
			devices = []map[string]any{}
		}
		identity := map[string]any{"device_id": "uninitialized"}
		repo := db.NewRuntimeRepository(store)
		devID, pubKey, fp, ok, idErr := repo.ReadDeviceIdentity(r.Context(), deviceKeystoreOrNil(ks))
		if idErr != nil {
			log.Warn().Err(idErr).Msg("runtime: failed to read device identity")
		} else if ok {
			identity["device_id"] = devID
			identity["public_key_hex"] = pubKey
			identity["fingerprint"] = fp
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"identity": identity,
			"devices":  devices,
		})
	}
}

// PairRuntimeDevice validates the client's Ed25519 public key, registers the
// device in pending state, and returns a single-use cryptographic challenge
// that must be signed to complete verification (KOP-182).
func PairRuntimeDevice(store *db.Store, ks *keystore.Keystore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DeviceID     string `json:"device_id"`
			PublicKeyHex string `json:"public_key_hex"`
			DeviceName   string `json:"device_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "invalid JSON body")
			return
		}
		body.DeviceID = strings.TrimSpace(body.DeviceID)
		body.DeviceName = strings.TrimSpace(body.DeviceName)
		body.PublicKeyHex = strings.TrimSpace(body.PublicKeyHex)
		if body.DeviceID == "" || body.PublicKeyHex == "" || body.DeviceName == "" {
			writeError(w, http.StatusBadRequest, "device_id, public_key_hex, and device_name are required")
			return
		}
		rtRepo := db.NewRuntimeRepository(store)
		// Ensure the daemon's own keystore-backed device identity exists when
		// the keystore is unlocked (explicit write path, never on GET).
		if ks != nil && ks.IsUnlocked() {
			if _, _, _, err := rtRepo.GetOrCreateDeviceIdentity(r.Context(), ks); err != nil {
				log.Warn().Err(err).Msg("runtime: failed to initialize keystore-backed device identity")
			}
		}
		challenge, expiresAt, err := rtRepo.PairDevice(r.Context(), body.DeviceID, body.PublicKeyHex, body.DeviceName)
		if err != nil {
			if errors.Is(err, db.ErrInvalidDevicePublicKey) {
				writeError(w, http.StatusBadRequest, err.Error())
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to pair device")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":                   true,
			"device_id":            body.DeviceID,
			"challenge":            challenge,
			"challenge_expires_at": expiresAt,
		})
	}
}

// VerifyPairedDevice verifies an Ed25519 signature over the device's active
// pairing challenge before transitioning it to verified state (KOP-182).
func VerifyPairedDevice(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		var body struct {
			SignatureHex string `json:"signature_hex"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeError(w, http.StatusBadRequest, "signature_hex JSON body is required")
			return
		}
		body.SignatureHex = strings.TrimSpace(body.SignatureHex)
		if body.SignatureHex == "" {
			writeError(w, http.StatusBadRequest, "signature_hex is required")
			return
		}
		rtRepo := db.NewRuntimeRepository(store)
		err := rtRepo.VerifyPairedDevice(r.Context(), id, body.SignatureHex)
		if err != nil {
			switch {
			case errors.Is(err, db.ErrPairedDeviceNotFound):
				writeError(w, http.StatusNotFound, "paired device not found")
			case errors.Is(err, db.ErrDeviceChallengeMissingOrExpired):
				writeError(w, http.StatusBadRequest, err.Error())
			case errors.Is(err, db.ErrDeviceSignatureInvalid):
				writeError(w, http.StatusForbidden, err.Error())
			default:
				writeError(w, http.StatusInternalServerError, "failed to verify paired device")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device_id": id})
	}
}

// UnpairDevice removes a paired device.
func UnpairDevice(store *db.Store) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := chi.URLParam(r, "id")
		rtRepo := db.NewRuntimeRepository(store)
		affected, err := rtRepo.UnpairDevice(r.Context(), id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to unpair device")
			return
		}
		if affected == 0 {
			writeError(w, http.StatusNotFound, "paired device not found")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "device_id": id})
	}
}
