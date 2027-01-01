package llm

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	hostsampler "roboticus/internal/hostresources/sampler"
)

const (
	visionPreprocessingPrompt       = "Describe the supplied image evidence factually. Base the answer only on visible image content. Do not infer identity, intent, or hidden context."
	visionEvidenceInstructionPrefix = "Use this evidence as the visible content of the attached image when answering. Do not ask the user to upload the image again merely because the final route receives text-only evidence."
	visionEvidenceMemoMaxEntries    = 256
	// imageNotShownNote replaces an image on a route that cannot read images, so the model can tell
	// the operator it did not see the image instead of the turn failing.
	imageNotShownNote = "[An image was attached here. It was not shown to you: this model cannot read images.]"
)

func (s *Service) preprocessImagesForTextOnlyRoute(ctx context.Context, req *Request, client *Client, target providerModel) error {
	if s == nil || req == nil || client == nil || client.provider == nil {
		return nil
	}
	if req.NoEscalate || !client.rejectsImages() || !requestContainsImageContent(req) {
		return nil
	}
	if !s.multimodal.VisionEnabled || !s.multimodal.AutoDescribeImages {
		req.Messages = replaceImageContentWithNote(req.Messages)
		return nil
	}

	description, visionRoute, err := s.describeImagesForTextRoute(ctx, req)
	if err != nil {
		return err
	}
	req.Messages = replaceImageContentWithVisionEvidence(req.Messages, description, visionRoute)

	log.Info().
		Str("text_route", target.provider+"/"+target.model).
		Str("vision_route", visionRoute).
		Msg("runtime vision preprocessing converted image content for text-only route")
	if obs := inferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("vision_preprocessing_finished", "ok",
			"vision preprocessing converted image content",
			"The runtime described image evidence with a vision route before sending text-only evidence to the selected model.",
			map[string]any{
				"text_provider":  target.provider,
				"text_model":     target.model,
				"vision_route":   visionRoute,
				"host_resources": hostsampler.Sample(ctx),
			},
		)
	}
	return nil
}

func (s *Service) resolveVisionClient() (string, string, string, *Client, error) {
	visionSpec := strings.TrimSpace(s.multimodal.VisionModel)
	if visionSpec == "" {
		return "", "", "", nil, core.NewError(core.ErrLLM, "image content requires multimodal.vision_model for centralized vision preprocessing")
	}
	visionProvider, visionModel := splitModelSpec(visionSpec)
	if visionProvider == "" || visionModel == "" {
		return "", "", "", nil, core.NewError(core.ErrLLM, fmt.Sprintf("invalid multimodal.vision_model %q; expected provider/model", visionSpec))
	}
	client, ok := s.providers[visionProvider]
	if !ok || client == nil || client.provider == nil {
		return "", "", "", nil, core.NewError(core.ErrLLM, fmt.Sprintf("vision provider %q is not configured", visionProvider))
	}
	if client.rejectsImages() {
		return "", "", "", nil, core.NewError(core.ErrLLM, fmt.Sprintf("vision provider %q does not support image content", visionProvider))
	}
	return visionSpec, visionProvider, visionModel, client, nil
}

func (s *Service) lookupMemoizedVision(ctx context.Context, memoKey string) (string, string, bool) {
	if s.visionMemo == nil || memoKey == "" {
		return "", "", false
	}
	description, route, ok := s.visionMemo.Get(memoKey)
	if !ok {
		return "", "", false
	}
	log.Info().
		Str("vision_route", route).
		Str("turn_id", core.TurnIDFromCtx(ctx)).
		Msg("runtime vision preprocessing reused turn-scoped image evidence")
	if obs := inferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("vision_preprocessing_reused", "ok",
			"reused turn-scoped vision evidence",
			"The runtime reused image evidence already generated during this turn instead of reinterpreting the same media.",
			map[string]any{"vision_route": route},
		)
	}
	return description, route, true
}

func collectVisionPromptParts(messages []Message) []ContentPart {
	parts := []ContentPart{TextPart(visionPreprocessingPrompt)}
	for _, msg := range messages {
		if text := strings.TrimSpace(msg.Content); text != "" {
			parts = append(parts, TextPart("User prompt context: "+text))
		}
		for _, part := range msg.ContentParts {
			if part.Type == ContentPartText && strings.TrimSpace(part.Text) != "" {
				parts = append(parts, TextPart("User prompt context: "+strings.TrimSpace(part.Text)))
			} else if isImageContentPart(part) {
				parts = append(parts, part)
			}
		}
	}
	return parts
}

func (s *Service) describeImagesForTextRoute(ctx context.Context, req *Request) (string, string, error) {
	visionSpec, visionProvider, visionModel, client, err := s.resolveVisionClient()
	if err != nil {
		return "", "", err
	}
	memoKey := visionEvidenceMemoKey(ctx, visionSpec, req)
	if description, route, ok := s.lookupMemoizedVision(ctx, memoKey); ok {
		return description, route, nil
	}

	parts := collectVisionPromptParts(req.Messages)
	if !requestPartsContainImage(parts) {
		return "", "", nil
	}

	visionReq := &Request{
		Model:            visionModel,
		Messages:         []Message{{Role: "user", ContentParts: parts}},
		MaxTokens:        512,
		ModelCallTimeout: req.ModelCallTimeout,
	}
	if obs := inferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("vision_preprocessing_started", "running",
			"starting runtime vision preprocessing",
			"The runtime is using a configured vision route to describe image evidence for a text-only model.",
			map[string]any{
				"vision_provider": visionProvider,
				"vision_model":    visionModel,
				"image_parts":     countImageParts(parts),
			},
		)
	}
	prepared, err := client.prepareRequest(visionReq, false)
	if err != nil {
		return "", visionSpec, core.WrapError(core.ErrLLM, "vision preprocessing request preparation failed", err)
	}
	resp, _, err := client.completePrepared(ctx, prepared, visionReq.Model, visionReq.ModelCallTimeout)
	if err != nil {
		return "", visionSpec, core.WrapError(core.ErrLLM, "vision preprocessing failed", err)
	}
	description := strings.TrimSpace(resp.Content)
	if description == "" {
		return "", visionSpec, core.NewError(core.ErrLLM, "vision preprocessing returned empty description")
	}
	if s.visionMemo != nil && memoKey != "" {
		s.visionMemo.Put(memoKey, description, visionSpec)
	}
	return description, visionSpec, nil
}

func requestContainsImageContent(req *Request) bool {
	if req == nil {
		return false
	}
	for _, msg := range req.Messages {
		if requestPartsContainImage(msg.ContentParts) {
			return true
		}
	}
	return false
}

func requestPartsContainImage(parts []ContentPart) bool {
	for _, part := range parts {
		if isImageContentPart(part) {
			return true
		}
	}
	return false
}

func countImageParts(parts []ContentPart) int {
	count := 0
	for _, part := range parts {
		if isImageContentPart(part) {
			count++
		}
	}
	return count
}

func replaceImageContentWithVisionEvidence(messages []Message, description, visionRoute string) []Message {
	if strings.TrimSpace(description) == "" {
		return messages
	}
	out := make([]Message, len(messages))
	inserted := false
	evidence := "\n\nRuntime vision evidence (generated by " + visionRoute + " from the attached image; authoritative for this turn): " + strings.TrimSpace(description) + "\n" + visionEvidenceInstructionPrefix
	for i, msg := range messages {
		out[i] = msg
		if !requestPartsContainImage(msg.ContentParts) {
			continue
		}
		projection := ContentPartsTextProjection(msg.ContentParts)
		content := strings.TrimSpace(firstNonEmpty(msg.Content, projection))
		if !inserted {
			content += evidence
			inserted = true
		}
		out[i].Content = strings.TrimSpace(content)
		out[i].ContentParts = nil
	}
	return out
}

// replaceImageContentWithNote turns each message's image parts into imageNotShownNote and keeps
// its text, for a route that cannot read images and has no vision route to describe them.
func replaceImageContentWithNote(messages []Message) []Message {
	out := make([]Message, len(messages))
	for i, msg := range messages {
		out[i] = msg
		if !requestPartsContainImage(msg.ContentParts) {
			continue
		}
		text := strings.TrimSpace(firstNonEmpty(msg.Content, ContentPartsTextProjection(msg.ContentParts)))
		out[i].Content = strings.TrimSpace(text + "\n\n" + imageNotShownNote)
		out[i].ContentParts = nil
	}
	return out
}

type visionEvidenceMemo struct {
	mu         sync.Mutex
	entries    map[string]visionEvidenceMemoEntry
	insertions []string
	maxEntries int
}

type visionEvidenceMemoEntry struct {
	Description string
	Route       string
}

func newVisionEvidenceMemo() *visionEvidenceMemo {
	return &visionEvidenceMemo{
		entries:    make(map[string]visionEvidenceMemoEntry),
		maxEntries: visionEvidenceMemoMaxEntries,
	}
}

func (m *visionEvidenceMemo) Get(key string) (string, string, bool) {
	if m == nil || strings.TrimSpace(key) == "" {
		return "", "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	entry, ok := m.entries[key]
	return entry.Description, entry.Route, ok
}

func (m *visionEvidenceMemo) Put(key, description, route string) {
	if m == nil || strings.TrimSpace(key) == "" || strings.TrimSpace(description) == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.entries[key]; !exists {
		m.insertions = append(m.insertions, key)
	}
	m.entries[key] = visionEvidenceMemoEntry{Description: strings.TrimSpace(description), Route: strings.TrimSpace(route)}
	m.evictLocked()
}

func (m *visionEvidenceMemo) evictLocked() {
	limit := m.maxEntries
	if limit <= 0 {
		limit = visionEvidenceMemoMaxEntries
	}
	for len(m.entries) > limit && len(m.insertions) > 0 {
		oldest := m.insertions[0]
		m.insertions = m.insertions[1:]
		delete(m.entries, oldest)
	}
}

func visionEvidenceMemoKey(ctx context.Context, visionSpec string, req *Request) string {
	turnID := strings.TrimSpace(core.TurnIDFromCtx(ctx))
	if turnID == "" || req == nil {
		return ""
	}
	h := sha256.New()
	h.Write([]byte(turnID))
	h.Write([]byte{0})
	h.Write([]byte(strings.TrimSpace(visionSpec)))
	imageCount := 0
	for _, msg := range req.Messages {
		for _, part := range msg.ContentParts {
			if !isImageContentPart(part) {
				continue
			}
			imageCount++
			h.Write([]byte{0})
			h.Write([]byte(part.Type))
			h.Write([]byte{0})
			h.Write([]byte(part.MediaType))
			h.Write([]byte{0})
			h.Write([]byte(part.Data))
			h.Write([]byte{0})
			h.Write([]byte(part.URL))
			h.Write([]byte{0})
			h.Write([]byte(part.StorageRef))
			h.Write([]byte{0})
			h.Write([]byte(part.Name))
		}
	}
	if imageCount == 0 {
		return ""
	}
	return hex.EncodeToString(h.Sum(nil))
}
