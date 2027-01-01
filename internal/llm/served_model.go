package llm

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// servedModelProbeTimeout bounds one served-model probe. The endpoint is a loopback metadata
// read, so a slow answer means the server is wedged, not busy.
const servedModelProbeTimeout = 5 * time.Second

// ggufExt is the file extension a served model id may carry. A label may name the file with or
// without it; both forms name the same file.
const ggufExt = ".gguf"

// ServedBinding records which file a local server answered with for an exercised label.
type ServedBinding struct {
	Label  string // the exercised route, provider/model-id
	Served string // basename of the file the server reports it has loaded
}

// ServedModelMatchesLabel reports whether the file a local server says it serves is the model
// the label names. A label's model id is free text, so only these exact bindings count
// (case-insensitive; the ".gguf" extension is optional on both sides):
//  1. the model id IS the served file (the form syncBundledChatPrimary writes);
//  2. the model id is a catalog ID, and that catalog entry pins the served file;
//  3. the label is the configured primary or a configured fallback, and the served file is the
//     configured chat host file. The operator wrote that pairing, and production serves it.
//
// Anything else is refused. There is no fuzzy name matching: a near-miss name is a different
// file, and attributing it would make every row describe the wrong model.
func ServedModelMatchesLabel(cfg *core.Config, label, served string) bool {
	servedStem := ggufStem(served)
	if servedStem == "" {
		return false
	}
	_, modelID := splitModelSpec(strings.TrimSpace(label))
	if ggufStem(modelID) == servedStem {
		return true
	}
	if m, ok := ChatModelByID(modelID); ok && ggufStem(m.GGUF.File) == servedStem {
		return true
	}
	if cfg == nil || !labelIsConfiguredRoute(cfg, label) {
		return false
	}
	spec, enabled := EffectiveChatHost(cfg)
	return enabled && ggufStem(spec.File) == servedStem
}

// VerifyLocalServedModels probes every exercised local model whose server reports what it has
// loaded, and refuses the run when a label is not bound to the served file. It returns one
// binding per probed label so the caller can show and record what will answer.
//
// Probed: the bundled chat route, and local providers that speak the OpenAI wire format
// (llama-server, MLX). Not probed: cloud providers (not ours to attribute) and Ollama (it serves
// many models by name; its own sampler checks the model is present).
func VerifyLocalServedModels(ctx context.Context, cfg *core.Config, labels []string) ([]ServedBinding, error) {
	var out []ServedBinding
	for _, label := range labels {
		baseURL, ok := localServedModelBaseURL(cfg, label)
		if !ok {
			continue
		}
		raw, ok := ProbeBundledChatModel(ctx, baseURL, servedModelProbeTimeout)
		if !ok {
			return out, fmt.Errorf(
				"the local server for %q at %s will not say which model it has loaded, so its answers "+
					"cannot be attributed; check that it is up and serves /v1/models", label, baseURL)
		}
		served := SafeArtifactBasename(strings.TrimSpace(raw))
		match := ServedModelMatchesLabel(cfg, label, served)
		log.Info().Str("wanted", label).Str("served", served).Str("server", baseURL).
			Bool("match", match).Msg("exercise served-model check")
		if !match {
			return out, fmt.Errorf(
				"the local server at %s is serving %q, but this run is measuring %q; every row would be "+
					"labelled %q and answered by %q. Exercise a label bound to the served file (the file "+
					"name, a catalog ID, or the configured primary/fallback), or repin the host",
				baseURL, served, label, label, served)
		}
		out = append(out, ServedBinding{Label: label, Served: served})
	}
	return out, nil
}

// ProbeLocalServedModel returns the basename of the file the local server behind label reports
// it has loaded. ok is false when the label is not probed (see VerifyLocalServedModels) or the
// server does not answer within timeout.
func ProbeLocalServedModel(ctx context.Context, cfg *core.Config, label string, timeout time.Duration) (string, bool) {
	baseURL, ok := localServedModelBaseURL(cfg, label)
	if !ok {
		return "", false
	}
	raw, ok := ProbeBundledChatModel(ctx, baseURL, timeout)
	if !ok {
		return "", false
	}
	return SafeArtifactBasename(strings.TrimSpace(raw)), true
}

// localServedModelBaseURL resolves the server root to probe for label, or ok=false when the label
// is not a probed local route.
func localServedModelBaseURL(cfg *core.Config, label string) (string, bool) {
	if IsBundledChatRoute(label) {
		return SidecarBaseURL(SidecarPortFromEnv(EnvChatSidecarPort, DefaultChatSidecarPort)), true
	}
	if cfg == nil {
		return "", false
	}
	provider, _ := splitModelSpec(strings.TrimSpace(label))
	prov, ok := cfg.Providers[provider]
	if !ok || !prov.IsLocal || strings.EqualFold(prov.Format, "ollama") || strings.TrimSpace(prov.URL) == "" {
		return "", false
	}
	base := strings.TrimRight(strings.TrimSpace(prov.URL), "/")
	return strings.TrimSuffix(base, "/v1"), true
}

func labelIsConfiguredRoute(cfg *core.Config, label string) bool {
	label = strings.TrimSpace(label)
	if strings.TrimSpace(cfg.Models.Primary) == label {
		return true
	}
	for _, fb := range cfg.Models.Fallback {
		if strings.TrimSpace(fb) == label {
			return true
		}
	}
	return false
}

func ggufStem(name string) string {
	base := strings.ToLower(SafeArtifactBasename(strings.TrimSpace(name)))
	if base == string(filepath.Separator) || base == "." {
		return ""
	}
	return strings.TrimSuffix(base, ggufExt)
}
