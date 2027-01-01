// Code organization: browser construction split from browser.go (~500-line cap).
package browser

import (
	"net/http"
	"path/filepath"
	"strings"
	"time"

	"roboticus/internal/httpx"
)

// NewBrowser creates a browser automation instance.
func NewBrowser(cfg BrowserConfig) *Browser {
	return NewBrowserWithHTTP(cfg, nil)
}

// NewBrowserWithHTTP creates a browser with an injected HTTP client.
func NewBrowserWithHTTP(cfg BrowserConfig, httpClient httpx.HTTPDoer) *Browser {
	cfg.Backend = normalizeBackend(cfg.Backend)
	if cfg.CDPPort == 0 {
		cfg.CDPPort = DefaultCDPPort
	}
	if cfg.TimeoutSeconds == 0 {
		cfg.TimeoutSeconds = DefaultTimeoutSeconds
	}
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: time.Duration(cfg.TimeoutSeconds) * time.Second,
		}
	}
	b := &Browser{
		cfg:    cfg,
		client: httpClient,
		nav:    newNavProvenance(),
	}
	if dir := strings.TrimSpace(cfg.ProfileDir); dir != "" {
		b.nav.attachLinkGraphPath(filepath.Join(dir, linkGraphFilename))
	}
	switch cfg.Backend {
	case BackendCarbonyl:
		b.backend = NewCarbonylBackend(CarbonylConfig{
			BinaryPath:     cfg.CarbonylPath,
			ExtraArgs:      strings.Fields(cfg.CarbonylArgs),
			TimeoutSeconds: cfg.TimeoutSeconds,
			Sandbox:        cfg.Sandbox,
		})
	case BackendAgentBrowser:
		b.backend = NewAgentBrowserBackend(AgentBrowserConfig{
			BinaryPath:     cfg.ExecutablePath,
			TimeoutSeconds: cfg.TimeoutSeconds,
		})
	}
	return b
}

func normalizeBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", BackendNativeCDP:
		return BackendNativeCDP
	case BackendCarbonyl:
		return BackendCarbonyl
	case BackendAgentBrowser, BackendAgentBrowserDash:
		return BackendAgentBrowser
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}
