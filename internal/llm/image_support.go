package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// ImageSupport is whether the model on a route can see an attached image. The agent is told this
// in its Runtime Context, so it can say so before the operator sends a photo.
type ImageSupport string

const (
	ImagesReadDirectly ImageSupport = "direct"    // the model reads image parts itself
	ImagesDescribed    ImageSupport = "described" // a vision route describes each image first
	ImagesNotRead      ImageSupport = "none"      // the model gets imageNotShownNote instead
	ImagesUnknown      ImageSupport = "unknown"   // no config says, and the server did not answer
)

const (
	// imageProbeInterval bounds how long a server's answer (or a rejection) stands before the
	// server is asked again. llama-server changes its answer when restarted with or without
	// --mmproj, and that can happen while Roboticus keeps running.
	imageProbeInterval = 5 * time.Minute
	imageProbeTimeout  = 2 * time.Second
	llamaPropsPath     = "/props"
)

// imageCapability is what this process has observed about a route's image support.
type imageCapability struct {
	mu        sync.Mutex
	known     bool
	reads     bool
	checkedAt time.Time
}

func (c *imageCapability) set(reads bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.known, c.reads, c.checkedAt = true, reads, time.Now()
}

// markChecked records a check that gave no answer, so the next one waits out the interval too.
func (c *imageCapability) markChecked() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.checkedAt = time.Now()
}

// markRejected records that the server refused an image part.
func (c *imageCapability) markRejected() { c.set(false) }

func (c *imageCapability) state() (known, reads, stale bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.known, c.reads, time.Since(c.checkedAt) > imageProbeInterval
}

// ImageSupport reports whether the model on spec ("provider/model") can see an attached image.
// Config that marks the provider text-only wins. Otherwise a local OpenAI-format server is asked
// at /props (llama-server reports modalities.vision), at most once per imageProbeInterval.
func (s *Service) ImageSupport(ctx context.Context, spec string) ImageSupport {
	provider, _ := splitModelSpec(spec)
	client, ok := s.providers[provider]
	if !ok || client == nil || client.provider == nil {
		return ImagesUnknown
	}
	if !client.provider.Behavior.RejectImageContent {
		client.refreshImageCapability(ctx)
	}
	if !client.rejectsImages() {
		if known, reads, _ := client.images.state(); known && reads {
			return ImagesReadDirectly
		}
		return ImagesUnknown
	}
	if s.multimodal.VisionEnabled && s.multimodal.AutoDescribeImages && strings.TrimSpace(s.multimodal.VisionModel) != "" {
		return ImagesDescribed
	}
	return ImagesNotRead
}

// refreshImageCapability asks a local server for its modalities when the last answer is stale.
// A failed probe keeps the last answer (no answer is not evidence either way) and is not retried
// before the interval, so a server without /props (Ollama, LM Studio) is not asked every turn.
func (c *Client) refreshImageCapability(ctx context.Context) {
	if !c.provider.IsLocal || c.provider.Format != FormatOpenAI {
		return
	}
	if _, _, stale := c.images.state(); !stale {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, imageProbeTimeout)
	defer cancel()
	url := strings.TrimRight(c.provider.URL, "/") + llamaPropsPath
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, url, nil)
	if err != nil {
		return
	}
	c.images.markChecked()
	resp, err := c.httpClient.Do(req)
	if err != nil {
		log.Debug().Err(err).Str("provider", c.provider.Name).Msg("image capability probe failed")
		return
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var props struct {
		Modalities *struct {
			Vision bool `json:"vision"`
		} `json:"modalities"`
	}
	if resp.StatusCode != http.StatusOK || json.Unmarshal(body, &props) != nil || props.Modalities == nil {
		log.Debug().Int("status", resp.StatusCode).Str("provider", c.provider.Name).Msg("image capability probe gave no modalities")
		return
	}
	c.images.set(props.Modalities.Vision)
	log.Info().Str("provider", c.provider.Name).Bool("vision", props.Modalities.Vision).Msg("image capability probed")
}

// ImageDescriptionModel returns the model that idle memory curation uses to describe a photo: the
// maintenance model when it reads images itself, else the vision model under the same consent the
// turn path needs (vision_enabled and auto_describe_images), and only when it is local: curation
// describes stored photos in bulk, and maintenance work never goes to a hosted route. ok is false
// when no model qualifies; reason then says why.
func (s *Service) ImageDescriptionModel(ctx context.Context) (model string, ok bool, reason string) {
	maintenance := s.MaintenanceModel()
	if s.ImageSupport(ctx, maintenance) == ImagesReadDirectly {
		return maintenance, true, ""
	}
	vision := strings.TrimSpace(s.multimodal.VisionModel)
	switch {
	case vision == "" || !s.multimodal.VisionEnabled || !s.multimodal.AutoDescribeImages:
		return "", false, "the maintenance model " + maintenance + " does not read images and image description is not enabled (multimodal.vision_enabled, auto_describe_images, vision_model)"
	case !s.isLocalModel(vision):
		return "", false, "the vision model " + vision + " is not local; curation does not send stored photos to a hosted route"
	}
	return vision, true, ""
}

// isLocalModel is whether the provider of spec ("provider/model") is configured and local.
func (s *Service) isLocalModel(spec string) bool {
	provider, _ := splitModelSpec(spec)
	client, ok := s.providers[provider]
	return ok && client != nil && client.provider != nil && client.provider.IsLocal
}
