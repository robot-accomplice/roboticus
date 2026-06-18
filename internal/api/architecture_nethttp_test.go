// Code organization: test file split by responsibility (~500-line cap).
package api

import (
	"os/exec"
	"strings"
	"testing"
)

// depCone returns the full transitive dependency list of pkg via `go list -deps`.
func depCone(t *testing.T, pkg string) []string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", pkg)
	cmd.Dir = repoRootPath()
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list -deps %s: %v", pkg, err)
	}
	return strings.Split(strings.TrimSpace(string(out)), "\n")
}

func coneContains(cone []string, dep string) bool {
	for _, d := range cone {
		if d == dep {
			return true
		}
	}
	return false
}

// TestArchitecture_CoreDoesNotDependOnNetHTTP enforces that internal/core stays
// free of net/http. core is a low-level package imported by internal/db (and most
// of the tree); pulling net/http into it dragged the whole HTTP server/client
// machinery into db's dependency cone. The net/http-using pieces (HTTPDoer, the
// OAuth PKCE flow, theme texture URL download) were hoisted into internal/httpx,
// internal/oauth, and internal/themestate respectively. This test fails RED if
// any of them (or new code) reintroduces net/http into core.
func TestArchitecture_CoreDoesNotDependOnNetHTTP(t *testing.T) {
	cone := depCone(t, "roboticus/internal/core")
	if coneContains(cone, "net/http") {
		t.Errorf("internal/core depends on net/http — keep net/http-using code out of core "+
			"(use internal/httpx / internal/oauth / internal/themestate). Cone size: %d", len(cone))
	}
}

// TestArchitecture_DBNetHTTPConeIsEmpty asserts that internal/db's transitive
// dependency cone contains no net/http. db previously pulled net/http only via
// internal/core; with core decoupled the cone must be empty. This is the audit
// finding's forcing function: a regression that re-links net/http into db (most
// likely by reintroducing it into core) fails the build here.
func TestArchitecture_DBNetHTTPConeIsEmpty(t *testing.T) {
	cone := depCone(t, "roboticus/internal/db")
	if coneContains(cone, "net/http") {
		t.Errorf("internal/db transitively depends on net/http — the db dependency cone must be "+
			"net/http-free. Cone size: %d", len(cone))
	}
}
