// Code organization: part of package daemon, split by responsibility to honor the ~500-line cap.
package daemon

import (
	"reflect"
	"testing"

	"roboticus/internal/api"
	"roboticus/internal/core"
)

// startAPIServer translates core.Config's [server] section into the API server's own config, by
// hand, field by field. A field that is not copied is not a compile error and not a test failure
// anywhere else: it is a setting that silently does nothing. These tests make the translation's
// contents a reviewed decision instead of an accident.

// TestAPIServerConfig_CarriesTheAPIKey: an operator who sets server.api_key must get an enforced
// key. If the translation drops it, the daemon admits every loopback caller while the operator
// believes the API is authenticated (the pre-KOP-202 state).
func TestAPIServerConfig_CarriesTheAPIKey(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.APIKey = "configured-key"

	if got := apiServerConfigFrom(&cfg).APIKey; got != "configured-key" {
		t.Errorf("APIKey = %q, want %q: server.api_key must reach APIKeyAuth", got, "configured-key")
	}
}

func TestAPIServerConfig_CarriesTheSettingsItDoesOwn(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.Port = 21789
	cfg.Server.Bind = "127.0.0.1"

	got := apiServerConfigFrom(&cfg)
	if got.Port != 21789 {
		t.Errorf("Port = %d, want 21789", got.Port)
	}
	if got.Bind != "127.0.0.1" {
		t.Errorf("Bind = %q, want 127.0.0.1", got.Bind)
	}
}

// Guards against the translation being widened without thought: if ServerConfig grows a field,
// this names it so the author decides whether [server] should drive it.
func TestAPIServerConfig_FieldsAreAccountedFor(t *testing.T) {
	known := map[string]bool{
		"Port": true, "Bind": true, "APIKey": true,
		"ReadTimeout": true, "WriteTimeout": true,
	}
	typ := reflect.TypeOf(api.ServerConfig{})
	for i := 0; i < typ.NumField(); i++ {
		if name := typ.Field(i).Name; !known[name] {
			t.Errorf("api.ServerConfig grew field %q. Decide whether core.Config's [server] "+
				"section must drive it, wire it in apiServerConfigFrom if so, and add it here. "+
				"A field left uncopied is a setting that silently does nothing", name)
		}
	}
}
