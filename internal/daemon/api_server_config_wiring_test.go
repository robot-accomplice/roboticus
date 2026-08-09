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

// TestAPIServerConfig_APIKeyIsNotWiredUntilAClientCanPresentIt guards a deliberate omission.
//
// This reads backwards -- a test asserting a credential is NOT applied -- so the reason has to
// live with it. Wiring server.api_key is a one-line change, and making it was tried (a767ec31,
// reverted). The moment APIKeyAuth receives a non-empty key it stops admitting loopback and
// answers 401 to every request without an x-api-key header, and NO first-party client can send
// one: the dashboard SPA blocks its own window.fetch to internal URLs by design and is pinned by
// test against depending on /api/ws-ticket, /ws demands a ticket as soon as a key exists,
// /api/ws-ticket is itself inside the authenticated group, and the CLI has no key flag. The
// operator who followed the product's own documentation lost their dashboard with no in-product
// recovery.
//
// So this must stay red-on-rewire until the client work lands with it. If you are here because
// this test failed, you wired the key: good, but ship it WITH a loopback-reachable dashboard and
// ticket endpoint, ticket acquisition in the SPA, a CLI flag, and a test that builds a server
// WITH a key and asserts / and /ws still work. Then delete this test and assert those instead.
func TestAPIServerConfig_APIKeyIsNotWiredUntilAClientCanPresentIt(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Server.APIKey = "configured-key"

	if got := apiServerConfigFrom(&cfg).APIKey; got != "" {
		t.Errorf("APIKey = %q: enforcing the key locks every first-party client out of the "+
			"daemon, because none of them can present one. Wire it only together with the "+
			"client-side work; see the comment above this test", got)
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
