package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// The /mcp gateway route must not exist.
//
// The route served the agent's whole tool surface over JSON-RPC with no authentication: any caller
// that could reach the port could list and call every tool. It was registered among the PUBLIC
// routes, so no API key and no loopback check applied. The route was never live, because no
// production code set AppState.MCPGateway, but a one-line assignment was all that stood between the
// tool surface and the network.
//
// This test fails if anyone re-adds /mcp to registerPublicRoutes. An authenticated /mcp route is
// allowed; it belongs in the authenticated group and will not make this test fail.
func TestPublicRoutes_MCPGatewayRouteIsAbsent(t *testing.T) {
	r := chi.NewRouter()
	registerPublicRoutes(r, &AppState{})

	for _, method := range []string{http.MethodPost, http.MethodGet} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, "/mcp", nil))

		if rec.Code != http.StatusNotFound {
			t.Errorf("%s /mcp returned %d, want %d: an unauthenticated MCP gateway exposes every tool to any caller",
				method, rec.Code, http.StatusNotFound)
		}
	}
}
