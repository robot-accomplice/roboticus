package llm

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
)

const (
	// DefaultControllerSidecarPort is the loopback port for the optional
	// auxiliary/controller llama.cpp sidecar (KOP-59). Distinct from embedder
	// (11435), chat (11436), whisper (11437), and whisper upstream (11438).
	DefaultControllerSidecarPort = 11439

	// EnvControllerSidecarPort overrides DefaultControllerSidecarPort for
	// co-located test/soak instances.
	EnvControllerSidecarPort = "ROBOTICUS_CONTROLLER_SIDECAR_PORT"

	// DefaultControllerCtxSize is the compact context window used for small
	// auxiliary controller models (0.3B-3B class).
	DefaultControllerCtxSize = 2048

	// DefaultControllerBatchSize bounds prompt ingestion batch size for the
	// auxiliary controller sidecar.
	DefaultControllerBatchSize = 512

	controllerSidecarClientName = "bundled-controller"
)

// EffectiveControllerHost resolves whether the optional auxiliary controller
// sidecar is enabled and returns its pinned GGUFSpec. Disabled by default and
// fail-quiet: activates only when Enable is true AND a valid GGUF is pinned.
func EffectiveControllerHost(cfg *core.Config) (spec GGUFSpec, enabled bool) {
	if cfg == nil {
		return GGUFSpec{}, false
	}
	host := cfg.Models.Controller
	if !host.Enable {
		return GGUFSpec{}, false
	}
	spec = GGUFSpec{
		Repo:     strings.TrimSpace(host.GGUF.Repo),
		Revision: strings.TrimSpace(host.GGUF.Revision),
		File:     strings.TrimSpace(host.GGUF.File),
		SHA256:   strings.TrimSpace(host.GGUF.SHA256),
		Size:     host.GGUF.Size,
		URL:      strings.TrimSpace(host.GGUF.URL),
	}
	if !spec.IsConfigured() {
		return GGUFSpec{}, false
	}
	return spec, true
}

// ControllerClient returns a dedicated OpenAI-compatible *Client pointing at
// the loopback controller sidecar port. By design (KOP-59) it returns a Client
// only and is NEVER registered as a chat routing Provider, so small controller
// models cannot pollute the chat fallback chain.
func ControllerClient(port int) (*Client, error) {
	if port <= 0 {
		port = SidecarPortFromEnv(EnvControllerSidecarPort, DefaultControllerSidecarPort)
	}
	p := &Provider{
		Name:           controllerSidecarClientName,
		URL:            SidecarBaseURL(port),
		Format:         FormatOpenAI,
		IsLocal:        true,
		MaxConcurrency: 1,
	}
	c, err := NewClient(p)
	if err != nil {
		return nil, fmt.Errorf("create controller sidecar client: %w", err)
	}
	return c, nil
}
