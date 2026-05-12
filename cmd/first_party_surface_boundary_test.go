package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirstPartyCLIAndTUIDoNotUseRoboticusAPILoopback(t *testing.T) {
	roots := []string{"cmd", "internal/tui"}
	for _, root := range roots {
		err := filepath.WalkDir("../"+root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				if entry.Name() == "vendor" || entry.Name() == "node_modules" {
					return filepath.SkipDir
				}
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			content := string(raw)
			for _, banned := range roboticusAPILoopbackMarkers() {
				if strings.Contains(content, banned) {
					t.Fatalf("first-party CLI/TUI code retained Roboticus API loopback marker %q in %s", banned, path)
				}
			}
			for _, banned := range []string{"APIGet(", "APIPost(", "APIPut(", "APIDelete(", "APIPatch(", "APIPostSlow("} {
				if strings.Contains(content, banned) {
					t.Fatalf("first-party CLI/TUI code retained API helper %q in %s", banned, path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", root, err)
		}
	}
}

func TestTUIUsesDirectLocalSeamNotBrowserTransport(t *testing.T) {
	roots := []string{"cmd/tuicmd", "internal/tui"}
	for _, root := range roots {
		err := filepath.WalkDir("../"+root, func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() {
				return nil
			}
			if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			raw, readErr := os.ReadFile(path)
			if readErr != nil {
				return readErr
			}
			content := string(raw)
			for _, banned := range []string{"github.com/coder/websocket", "websocket.Dial", `"/ws"`, `"ws://`, `"wss://`} {
				if strings.Contains(content, banned) {
					t.Fatalf("TUI production code retained browser/websocket transport marker %q in %s", banned, path)
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("scan %s: %v", root, err)
		}
	}
}

func TestFirstPartyUIFunctionalityAuditCoversCLIAndTUI(t *testing.T) {
	raw, err := os.ReadFile("../docs/testing/first-party-ui-functionality-audit.md")
	if err != nil {
		t.Fatalf("read first-party UI functionality audit: %v", err)
	}
	audit := string(raw)
	for _, required := range []string{
		"| CLI |",
		"| TUI |",
		"NonRESTControlUnavailable",
		"isolated profile",
		"isolated config path",
		"isolated database",
		"TUI production code must not contain Roboticus `/api/**` loopback markers",
		"CLI commands do not use Roboticus HTTP API loopback",
		"TUI works through an approved direct local application/pipeline seam",
	} {
		if !strings.Contains(audit, required) {
			t.Fatalf("first-party UI functionality audit missing CLI/TUI release-gate text %q", required)
		}
	}
}

func roboticusAPILoopbackMarkers() []string {
	return []string{
		`"/api/agent`,
		`'/api/agent`,
		`"/api/config`,
		`'/api/config`,
		`"/api/sessions`,
		`'/api/sessions`,
		`"/api/memory`,
		`'/api/memory`,
		`"/api/cron`,
		`'/api/cron`,
		`"/api/skills`,
		`'/api/skills`,
		`"/api/subagents`,
		`'/api/subagents`,
		`"/api/wallet`,
		`'/api/wallet`,
		`"/api/stats`,
		`'/api/stats`,
		`"/api/routing`,
		`'/api/routing`,
		`"/api/models/available`,
		`'/api/models/available`,
		`"/api/models/exercise`,
		`'/api/models/exercise`,
		`"/api/providers`,
		`'/api/providers`,
		`"/api/keystore`,
		`'/api/keystore`,
		`"/api/channels`,
		`'/api/channels`,
		`"/api/mcp`,
		`'/api/mcp`,
		`"/api/runtime/mcp`,
		`'/api/runtime/mcp`,
		`"/api/roster`,
		`'/api/roster`,
		`"/api/health`,
		`'/api/health`,
		`"/api/logs`,
		`'/api/logs`,
		`"/api/ws-ticket`,
		`'/api/ws-ticket`,
		`"/api/themes`,
		`'/api/themes`,
		`"/api/traces`,
		`'/api/traces`,
		`"/api/observability`,
		`'/api/observability`,
		`"/api/recommendations`,
		`'/api/recommendations`,
		`"/api/services`,
		`'/api/services`,
	}
}
