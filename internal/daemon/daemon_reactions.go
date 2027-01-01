package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"roboticus/internal/core"

	"github.com/rs/zerolog/log"
)

const (
	EyeThemeFriendly = "friendly"
	EyeThemeRobotic  = "robotic"
	EyeThemeSerious  = "serious"
)

// ResolveEyeTheme deterministically selects an eye theme ("robotic", "serious",
// or "friendly") from an explicit setting or the agent's OS.toml personality.
// Defaults to "robotic" when unspecified.
func ResolveEyeTheme(configured string, osCfg *core.OsConfig) string {
	switch strings.ToLower(strings.TrimSpace(configured)) {
	case EyeThemeFriendly, EyeThemeRobotic, EyeThemeSerious:
		return strings.ToLower(strings.TrimSpace(configured))
	}
	if osCfg == nil {
		return EyeThemeRobotic
	}
	blob := strings.ToLower(strings.Join([]string{
		osCfg.Voice.Humor,
		osCfg.Voice.Formality,
		osCfg.Voice.Verbosity,
		osCfg.Voice.Warmth,
		osCfg.Voice.PromptText,
	}, " "))
	for _, kw := range []string{"playful", "cheerful", "bubbly", "cartoon", "whimsical", "rocky", "amaze!"} {
		if strings.Contains(blob, kw) {
			return EyeThemeFriendly
		}
	}
	for _, kw := range []string{"human", "serious", "formal", "executive", "stoic"} {
		if strings.Contains(blob, kw) {
			return EyeThemeSerious
		}
	}
	return EyeThemeRobotic
}

func (d *Daemon) effectiveEyeTheme() string {
	if d == nil {
		return EyeThemeRobotic
	}
	cfg := d.currentConfig()
	if cfg == nil {
		return EyeThemeRobotic
	}
	osCfg, err := core.LoadOsConfig(cfg.Agent.Workspace, "OS.toml")
	if err != nil {
		return ResolveEyeTheme(cfg.Listen.EyeTheme, nil)
	}
	return ResolveEyeTheme(cfg.Listen.EyeTheme, &osCfg)
}

const (
	microReactionDefaultHoldMs  = 4000
	microReactionCooldown       = 45 * time.Second
	arrivalGreetingMinCooldown  = 30 * time.Minute
)

var (
	microReactionMu   sync.Mutex
	microReactionLast = map[string]time.Time{}
)

// publishPresenceEmotion pushes an explicit Eyes emotion expression (e.g.
// "happy", "excited", "sad", "confused", "surprised") with a hold duration so
// the Eyes widget reflects real emotional reactions rather than only pipeline states.
func (d *Daemon) publishPresenceEmotion(emotion, detail string, holdMs int) {
	if d == nil || d.eventBus == nil || strings.TrimSpace(emotion) == "" {
		return
	}
	if holdMs <= 0 {
		holdMs = microReactionDefaultHoldMs
	}
	payload := map[string]any{
		"emotion": strings.TrimSpace(emotion),
		"detail":  detail,
		"hold_ms": holdMs,
	}
	if cfg := d.currentConfig(); cfg != nil {
		payload["listen_enabled"] = cfg.Listen.Enabled
		payload["camera_enabled"] = cfg.Camera.Enabled
		payload["speech_style"] = cfg.Voice.SpeechStyle
	}
	d.eventBus.PublishEvent("presence.state", payload)
}

// InferReplyEmotion deterministically maps a turn's outcome or reply text to
// an Eyes emotion key supported by eyes.html without spending an LLM call.
func InferReplyEmotion(reply string, err error) string {
	if err != nil {
		return "sad"
	}
	lower := strings.ToLower(strings.TrimSpace(reply))
	if lower == "" {
		return "neutral"
	}
	for _, proud := range []string{"all tests pass", "verified live", "cleanly deployed", "zero errors", "no errors"} {
		if strings.Contains(lower, proud) {
			return "proud"
		}
	}
	for _, neg := range []string{"failed", "error", "unable to", "cannot ", "couldn't", "blocked", "refused", "timeout", "snag"} {
		if strings.Contains(lower, neg) {
			return "sad"
		}
	}
	for _, warn := range []string{"warning", "risk", "careful", "caution", "degraded", "low memory", "almost full"} {
		if strings.Contains(lower, warn) {
			return "worried"
		}
	}
	for _, skep := range []string{"unlikely", "suspicious", "not convinced", "doubt", "actually, no"} {
		if strings.Contains(lower, skep) {
			return "skeptical"
		}
	}
	for _, q := range []string{"could you clarify", "which one", "not sure", "did you mean", "unclear"} {
		if strings.Contains(lower, q) {
			return "confused"
		}
	}
	for _, exc := range []string{"done!", "fixed!", "deployed!", "succeeded", "great news", "welcome back"} {
		if strings.Contains(lower, exc) {
			return "excited"
		}
	}
	for _, amused := range []string{"haha", "funny", "clever", "nice catch"} {
		if strings.Contains(lower, amused) {
			return "amused"
		}
	}
	if strings.HasSuffix(lower, "?") && len(lower) < 120 {
		return "curious"
	}
	return "happy"
}

// microReact triggers a fast, zero-LLM-token Eyes expression and optional
// short spoken reaction when a known user is nearby and awake. Cooldown-gated
// per kind so rapid events never spam audio.
func (d *Daemon) microReact(ctx context.Context, kind, emotion, spokenCue string, cooldown time.Duration) bool {
	if d == nil || d.stopping.Load() {
		return false
	}
	if cooldown <= 0 {
		cooldown = microReactionCooldown
	}
	now := time.Now()
	microReactionMu.Lock()
	if last, ok := microReactionLast[kind]; ok && now.Sub(last) < cooldown {
		microReactionMu.Unlock()
		return false
	}
	microReactionLast[kind] = now
	microReactionMu.Unlock()

	d.publishPresenceEmotion(emotion, spokenCue, microReactionDefaultHoldMs)
	log.Debug().Str("kind", kind).Str("emotion", emotion).Str("cue", spokenCue).Msg("micro-reaction triggered")

	if strings.TrimSpace(spokenCue) == "" {
		return true
	}
	cfg := d.currentConfig()
	if cfg == nil || !cfg.Voice.Enabled || d.listenProviderOverride != nil {
		return true
	}
	_, nearby, awake, _ := d.knownUserNearbyAndAwake(ctx)
	if !nearby || !awake {
		return true
	}
	go func() {
		speakCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		d.speakListenReply(speakCtx, spokenCue)
	}()
	return true
}

// arrivalMicroGreeting returns a concise, natural greeting for a returning known user.
func arrivalMicroGreeting(person string, now time.Time) string {
	name := strings.TrimSpace(person)
	if name == "" {
		return ""
	}
	h := now.Hour()
	switch {
	case h >= 5 && h < 12:
		return fmt.Sprintf("Good morning, %s.", name)
	case h >= 12 && h < 17:
		return fmt.Sprintf("Welcome back, %s.", name)
	default:
		return fmt.Sprintf("Good evening, %s.", name)
	}
}
