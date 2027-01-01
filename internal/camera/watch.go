package camera

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

// FrameEvaluator decides whether a captured camera frame satisfies a natural-language
// visual watch condition (for example, "someone enters the room" or "user is looking at phone").
type FrameEvaluator interface {
	EvaluateFrame(ctx context.Context, condition string, result *CaptureResult) (matched bool, note string, err error)
}

// WatchSpec configures one consent-gated visual watch session.
type WatchSpec struct {
	Condition   string
	Interval    time.Duration
	MaxDuration time.Duration
	Cooldown    time.Duration
	OneShot     bool
	Capture     CaptureRequest
	OnMatch     func(watchID, note string)
}

// WatchInfo describes a currently running visual watch.
type WatchInfo struct {
	ID        string    `json:"id"`
	Condition string    `json:"condition"`
	StartedAt time.Time `json:"started_at"`
	ExpiresAt time.Time `json:"expires_at"`
	OneShot   bool      `json:"one_shot"`
}

type activeWatch struct {
	info   WatchInfo
	cancel context.CancelFunc
}

// VisualWatchManager runs bounded, consent-gated local camera watch loops.
// Every frame capture goes through camera.Service.Capture so require_consent
// and retention rules remain structurally enforced.
type VisualWatchManager struct {
	cam                *Service
	evaluator          FrameEvaluator
	defaultInterval    time.Duration
	defaultMaxDuration time.Duration
	mu                 sync.Mutex
	watches            map[string]*activeWatch
	seq                atomic.Uint64
}

// NewVisualWatchManager creates a manager backed by cam and evaluator.
func NewVisualWatchManager(cam *Service, evaluator FrameEvaluator) *VisualWatchManager {
	return &VisualWatchManager{
		cam:       cam,
		evaluator: evaluator,
		watches:   make(map[string]*activeWatch),
	}
}

// SetDefaults overrides the default polling interval and max watch duration from config.
func (m *VisualWatchManager) SetDefaults(interval, maxDuration time.Duration) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.defaultInterval = interval
	m.defaultMaxDuration = maxDuration
	m.mu.Unlock()
}

// Start validates consent with an initial capture check (or config gate) and starts
// a bounded visual watch loop. Returns the new watch ID.
func (m *VisualWatchManager) Start(ctx context.Context, spec WatchSpec) (WatchInfo, error) {
	if m == nil || m.cam == nil {
		return WatchInfo{}, classify(FailureUnavailable, fmt.Errorf("camera service is unavailable"))
	}
	if m.evaluator == nil {
		return WatchInfo{}, classify(FailureUnavailable, fmt.Errorf("visual watch evaluator is unavailable"))
	}
	cond := strings.TrimSpace(spec.Condition)
	if cond == "" {
		return WatchInfo{}, fmt.Errorf("visual watch condition is required")
	}
	if m.cam.cfg.RequireConsent && normalizeConsent(spec.Capture.Consent) != llm.ConsentGranted {
		return WatchInfo{}, classify(FailureConsentDenied, fmt.Errorf("visual watch requires explicit camera consent"))
	}

	interval := spec.Interval
	if interval <= 0 {
		m.mu.Lock()
		interval = m.defaultInterval
		m.mu.Unlock()
	}
	if interval <= 0 {
		interval = time.Duration(core.DefaultCameraWatchIntervalSeconds) * time.Second
	}
	maxDur := spec.MaxDuration
	if maxDur <= 0 {
		m.mu.Lock()
		maxDur = m.defaultMaxDuration
		m.mu.Unlock()
	}
	if maxDur <= 0 {
		maxDur = time.Duration(core.DefaultCameraWatchMaxDurationMinutes) * time.Minute
	}
	cooldown := spec.Cooldown
	if cooldown <= 0 {
		cooldown = interval * 3
	}

	id := fmt.Sprintf("watch-%d", m.seq.Add(1))
	now := time.Now()
	info := WatchInfo{
		ID:        id,
		Condition: cond,
		StartedAt: now,
		ExpiresAt: now.Add(maxDur),
		OneShot:   spec.OneShot,
	}

	watchCtx, cancel := context.WithTimeout(ctx, maxDur)
	m.mu.Lock()
	m.watches[id] = &activeWatch{info: info, cancel: cancel}
	m.mu.Unlock()

	go m.run(watchCtx, id, cond, interval, cooldown, spec)
	return info, nil
}

func (m *VisualWatchManager) run(ctx context.Context, id, cond string, interval, cooldown time.Duration, spec WatchSpec) {
	defer func() {
		m.mu.Lock()
		if w, ok := m.watches[id]; ok {
			w.cancel()
			delete(m.watches, id)
		}
		m.mu.Unlock()
	}()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastNotify time.Time
	check := func() bool {
		res, err := m.cam.Capture(ctx, spec.Capture)
		if err != nil {
			return false
		}
		matched, note, err := m.evaluator.EvaluateFrame(ctx, cond, res)
		if err != nil || !matched {
			return false
		}
		if !lastNotify.IsZero() && time.Since(lastNotify) < cooldown {
			return false
		}
		lastNotify = time.Now()
		if spec.OnMatch != nil {
			spec.OnMatch(id, note)
		}
		return spec.OneShot
	}

	if check() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if check() {
				return
			}
		}
	}
}

// Stop cancels an active visual watch by ID. Returns true if the watch existed.
func (m *VisualWatchManager) Stop(id string) bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	w, ok := m.watches[strings.TrimSpace(id)]
	if ok {
		delete(m.watches, strings.TrimSpace(id))
	}
	m.mu.Unlock()
	if ok {
		w.cancel()
	}
	return ok
}

// List returns all currently active visual watches.
func (m *VisualWatchManager) List() []WatchInfo {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]WatchInfo, 0, len(m.watches))
	for _, w := range m.watches {
		out = append(out, w.info)
	}
	return out
}

// LLMFrameEvaluator evaluates camera frames locally using a multimodal llm.Completer
// with NoReasoning=true and NoEscalate=true to keep cost at $0.
type LLMFrameEvaluator struct {
	Completer llm.Completer
	Model     string
}

func (e *LLMFrameEvaluator) EvaluateFrame(ctx context.Context, condition string, result *CaptureResult) (bool, string, error) {
	if e == nil || e.Completer == nil {
		return false, "", fmt.Errorf("frame evaluator LLM is unavailable")
	}
	if result == nil {
		return false, "", fmt.Errorf("capture result is nil")
	}
	// APPROVED OFF-PIPELINE LLM CALLER: visual watch evaluates a single consented
	// camera frame against one condition with NoReasoning=true and NoEscalate=true.
	callCtx := llm.WithCostSource(core.WithLLMCaller(ctx, "visual_watch"), llm.CostSourceBackground, "visual_watch")
	resp, err := e.Completer.Complete(callCtx, &llm.Request{
		Model:     e.Model,
		AgentRole: "subagent",
		Messages: []llm.Message{
			{
				Role:    "system",
				Content: "You check a single camera frame against one condition. Reply with 'MATCH: yes - <brief note>' if the condition is clearly true, or 'MATCH: no - <brief note>' otherwise.",
			},
			{
				Role:         "user",
				Content:      "Condition: " + condition,
				ContentParts: []llm.ContentPart{result.EmbeddedContentPart()},
			},
		},
		MaxTokens:   80,
		NoReasoning: true,
		NoEscalate:  true,
	})
	if err != nil {
		return false, "", err
	}
	return ParseWatchMatch(resp.Content)
}

// ParseWatchMatch parses a structured "MATCH: yes/no - <note>" evaluator reply.
func ParseWatchMatch(reply string) (bool, string, error) {
	trimmed := strings.TrimSpace(reply)
	low := strings.ToLower(trimmed)
	if strings.HasPrefix(low, "match: yes") || strings.HasPrefix(low, "yes") {
		return true, trimmed, nil
	}
	if strings.HasPrefix(low, "match: no") || strings.HasPrefix(low, "no") {
		return false, trimmed, nil
	}
	return false, trimmed, nil
}

// GazeObservation describes where the agent's eyes should look and what expression
// to display based on a local camera frame.
type GazeObservation struct {
	GazeX      float64 `json:"gaze_x"`
	GazeY      float64 `json:"gaze_y"`
	Expression string  `json:"expression"`
	Subject    string  `json:"subject"`
}

// EvaluateGaze asks the local multimodal model to summarize the primary subject
// in the camera frame as normalized gaze coordinates ([-1,1]) and an expression.
func (e *LLMFrameEvaluator) EvaluateGaze(ctx context.Context, result *CaptureResult) (GazeObservation, error) {
	if e == nil || e.Completer == nil {
		return GazeObservation{}, fmt.Errorf("frame evaluator LLM is unavailable")
	}
	if result == nil {
		return GazeObservation{}, fmt.Errorf("capture result is nil")
	}
	// APPROVED OFF-PIPELINE LLM CALLER: camera gaze observation runs locally with
	// NoReasoning=true and NoEscalate=true under CostSourceBackground so it yields
	// to interactive turns and incurs zero cloud spend.
	callCtx := llm.WithCostSource(core.WithLLMCaller(ctx, "camera_gaze"), llm.CostSourceBackground, "camera_gaze")
	resp, err := e.Completer.Complete(callCtx, &llm.Request{
		Model:     e.Model,
		AgentRole: "subagent",
		Messages: []llm.Message{
			{
				Role: "system",
				Content: `Inspect the camera frame and reply with ONLY one JSON object:
{"gaze_x":0.0,"gaze_y":0.0,"expression":"neutral","subject":"2-5 word description"}
- gaze_x: horizontal position of the main person/object (-1.0 left edge, 0.0 center, 1.0 right edge)
- gaze_y: vertical position (-1.0 top, 0.0 center, 1.0 bottom)
- expression: one of neutral, happy, sad, angry, surprised, sleepy, thinking, curious, skeptical, excited, love, confused
- subject: brief 2-5 word description of what you see`,
			},
			{
				Role:         "user",
				Content:      "Where should your eyes look and what expression fits this scene?",
				ContentParts: []llm.ContentPart{result.EmbeddedContentPart()},
			},
		},
		MaxTokens:   80,
		NoReasoning: true,
		NoEscalate:  true,
	})
	if err != nil {
		return GazeObservation{}, err
	}
	return parseGazeObservation(resp.Content), nil
}

func parseGazeObservation(raw string) GazeObservation {
	s := strings.TrimSpace(raw)
	if start := strings.IndexByte(s, '{'); start >= 0 {
		if end := strings.LastIndexByte(s, '}'); end > start {
			s = s[start : end+1]
		}
	}
	var obs GazeObservation
	_ = json.Unmarshal([]byte(s), &obs)
	if obs.GazeX < -1 {
		obs.GazeX = -1
	} else if obs.GazeX > 1 {
		obs.GazeX = 1
	}
	if obs.GazeY < -1 {
		obs.GazeY = -1
	} else if obs.GazeY > 1 {
		obs.GazeY = 1
	}
	switch strings.ToLower(strings.TrimSpace(obs.Expression)) {
	case "neutral", "happy", "sad", "angry", "surprised", "sleepy", "thinking", "curious", "skeptical", "excited", "love", "confused":
		obs.Expression = strings.ToLower(strings.TrimSpace(obs.Expression))
	default:
		obs.Expression = "neutral"
	}
	obs.Subject = textutil.TruncateBytes(strings.TrimSpace(obs.Subject), 64)
	return obs
}
