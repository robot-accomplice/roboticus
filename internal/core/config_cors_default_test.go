package core

import "testing"

// TestDefaultCORS_NotWildcard pins the default off "*". Combined with APIKeyAuth authorizing any
// loopback RemoteAddr when no API key is configured (the out-of-the-box state), a wildcard CORS default
// advertised to every browser that any site could read this daemon's responses, and was one half of a
// drive-by chain (the other half being the missing REST Origin check, now api.SameOriginGuard).
func TestDefaultCORS_NotWildcard(t *testing.T) {
	for _, o := range DefaultConfig().CORS.AllowedOrigins {
		if o == "*" {
			t.Fatalf("default CORS AllowedOrigins must not contain \"*\", got %v", DefaultConfig().CORS.AllowedOrigins)
		}
	}
}
