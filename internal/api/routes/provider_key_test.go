package routes

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"roboticus/internal/keystore"
)

func TestSetProviderKey_AcceptsDashboardPayloadSpellings(t *testing.T) {
	for name, body := range map[string]string{
		"key":     `{"key":"sk-test"}`,
		"api_key": `{"api_key":"sk-test"}`,
		"apiKey":  `{"apiKey":"sk-test"}`,
	} {
		t.Run(name, func(t *testing.T) {
			ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{
				Path:       filepath.Join(t.TempDir(), "keystore.enc"),
				Passphrase: "test-pass",
			})
			if err != nil {
				t.Fatal(err)
			}
			r := chiRouter("PUT", "/api/providers/{provider}/key", SetProviderKey(ks))
			req := httptest.NewRequest("PUT", "/api/providers/venice/key", strings.NewReader(body))
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}
			if got := ks.GetOrEmpty("venice_api_key"); got != "sk-test" {
				t.Fatalf("venice_api_key = %q, want sk-test", got)
			}
		})
	}
}
