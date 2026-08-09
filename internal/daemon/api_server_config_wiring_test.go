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
// anywhere else: it is a setting that silently does nothing.
//
// server.api_key was exactly that. It was documented, validated, carried on the config struct, and
// read by APIKeyAuth -- but never copied here, so the middleware always saw "" and took the
// keyless-loopback branch no matter what the operator configured. There was no way to authenticate
// to the API at all, and every caller was admitted unauthenticated. It surfaced only when a soak
// run set the key and watched its turns still resolve to external authority.
//
// This test enumerates the fields that must survive that translation, so the next one added to
// [server] and forgotten fails here rather than being discovered in production. It asserts VALUES
// carried, not that a line exists.
func TestStartAPIServer_CarriesEverySecurityRelevantServerSetting(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.Port = 21789
	cfg.Server.Bind = "127.0.0.1"
	cfg.Server.APIKey = "configured-key"

	got := apiServerConfigFrom(&cfg)

	if got.APIKey != "configured-key" {
		t.Errorf("APIKey = %q, want the configured key. Empty means APIKeyAuth admits every "+
			"loopback caller unauthenticated and the operator's key is inert", got.APIKey)
	}
	if got.Port != 21789 {
		t.Errorf("Port = %d, want 21789", got.Port)
	}
	if got.Bind != "127.0.0.1" {
		t.Errorf("Bind = %q, want 127.0.0.1", got.Bind)
	}
}

// An unset key must stay unset rather than acquiring a default: a defaulted API key would be a
// shared secret every install knows, which is worse than none.
func TestStartAPIServer_UnsetKeyStaysUnset(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.APIKey = ""

	if got := apiServerConfigFrom(&cfg); got.APIKey != "" {
		t.Errorf("APIKey = %q for an unconfigured key; it must stay empty", got.APIKey)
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
