package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"roboticus/internal/api/routes"
	"roboticus/internal/keystore"
)

// The dashboard's "Unlock keystore" button trusts this answer. When the keystore failed to open at
// boot, every provider key lookup and every key save fails; an "already_unlocked" reply tells the
// operator the opposite and hides why. Both adapters must report the real lock state (Rust's
// keystore_unlock checks is_unlocked() and returns 409 when it stays locked).
func TestKeystoreUnlock_ReportsRealLockState(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	tmp := t.TempDir()
	locked, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(tmp, "locked.enc")})
	if err != nil {
		t.Fatalf("open locked keystore: %v", err)
	}
	unlocked, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(tmp, "open.enc"), Passphrase: "pw"})
	if err != nil {
		t.Fatalf("open keystore: %v", err)
	}

	cases := []struct {
		name     string
		ks       *keystore.Keystore
		wantCode int
		wantType string
	}{
		{"nil keystore (open failed at boot)", nil, http.StatusConflict, "keystore.unlock.error"},
		{"keystore without passphrase", locked, http.StatusConflict, "keystore.unlock.error"},
		{"unlocked keystore", unlocked, http.StatusOK, "keystore.unlock.response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			routes.KeystoreUnlock(tc.ks)(rec, httptest.NewRequest(http.MethodPost, "/api/keystore/unlock", nil))
			if rec.Code != tc.wantCode {
				t.Fatalf("REST status = %d, want %d; body = %s", rec.Code, tc.wantCode, rec.Body.String())
			}

			payload, _ := json.Marshal(ControlCommand{Command: controlKeystoreUnlock, Patch: map[string]any{"request_id": "r1"}})
			msg := handleWebSocketControl(context.Background(), WSHandlerDeps{Keystore: tc.ks}, payload)
			if msg.Type != tc.wantType {
				t.Fatalf("WS type = %q, want %q; data = %#v", msg.Type, tc.wantType, msg.Data)
			}
			if data, _ := msg.Data.(map[string]any); data["request_id"] != "r1" {
				t.Fatalf("WS reply lost request_id, so the dashboard promise never settles: %#v", msg.Data)
			}
		})
	}
}
