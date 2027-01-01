package daemon

import (
	"context"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/channel"
	"roboticus/internal/llm"
	"roboticus/internal/textutil"
)

const (
	// Strict anti-narration gates (#441): fast turns and single-step lookups stay
	// silent so the agent never slips into wanton self-narration.
	turnProgressMinElapsed  = 15 * time.Second
	turnProgressMinStep     = 2
	turnProgressMinInterval = 20 * time.Second
	turnProgressMaxChars    = 200
	turnProgressCallTimeout = 5 * time.Second
)

var (
	progressFenceRE    = regexp.MustCompile("(?s)```.*?```")
	progressTagRE      = regexp.MustCompile(`(?is)</?(?:tool_call|tool_result|arg_key|arg_value|run)\b[^>]*>`)
	progressBoundaryRE = regexp.MustCompile(`(?i)<<<(?:END_)?(?:UNTRUSTED_CONTENT|TRUST_BOUNDARY)[^>]*>>>?`)
	progressSpaceRE    = regexp.MustCompile(`\s+`)
)

// turnProgressRelay manages at most one edit-in-place status message for a long
// multi-step turn on a channel that supports message editing and deletion (#441).
// All network calls are serialized on one mutex with bounded timeouts and never
// block the agent loop; Close deletes the temporary message before the final reply.
type turnProgressRelay struct {
	adapter  channel.ProgressMessageAdapter
	platform string
	chatID   string
	now      func() time.Time

	startedAt   time.Time
	minElapsed  time.Duration
	minStep     int
	minInterval time.Duration

	mu       sync.Mutex
	closed   bool
	msgID    string
	lastSent time.Time
	lastText string
}

func (d *Daemon) newTurnProgressRelay(platform, chatID string) *turnProgressRelay {
	if d == nil || d.router == nil || platform == "" || chatID == "" {
		return nil
	}
	adapter, ok := d.router.GetAdapter(platform).(channel.ProgressMessageAdapter)
	if !ok || adapter == nil {
		return nil
	}
	return newTurnProgressRelayWithClock(adapter, platform, chatID, time.Now)
}

func newTurnProgressRelayWithClock(adapter channel.ProgressMessageAdapter, platform, chatID string, now func() time.Time) *turnProgressRelay {
	if now == nil {
		now = time.Now
	}
	return &turnProgressRelay{
		adapter:     adapter,
		platform:    platform,
		chatID:      chatID,
		now:         now,
		startedAt:   now(),
		minElapsed:  turnProgressMinElapsed,
		minStep:     turnProgressMinStep,
		minInterval: turnProgressMinInterval,
	}
}

// OnStep evaluates model-authored intermediate text emitted alongside tool_calls.
// It is a no-op until both step and elapsed thresholds are met, enforces a minimum
// cooldown and deduplication, and sanitizes out any code/JSON/markup.
func (r *turnProgressRelay) OnStep(ctx context.Context, step int, rawText string) {
	if r == nil || step < r.minStep {
		return
	}
	clean := sanitizeTurnProgressText(rawText)
	if clean == "" {
		return
	}

	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return
	}
	now := r.now()
	elapsed := now.Sub(r.startedAt)
	if elapsed < r.minElapsed {
		r.mu.Unlock()
		return
	}
	if !r.lastSent.IsZero() && now.Sub(r.lastSent) < r.minInterval {
		r.mu.Unlock()
		return
	}
	if strings.EqualFold(clean, r.lastText) {
		r.mu.Unlock()
		return
	}
	msgID := r.msgID
	r.lastSent = now
	r.lastText = clean
	r.mu.Unlock()

	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnProgressCallTimeout)
	defer cancel()

	action := "edited"
	if msgID == "" {
		action = "sent"
		newID, err := r.adapter.SendProgressMessage(callCtx, r.chatID, clean)
		if err != nil {
			log.Warn().Err(err).Str("platform", r.platform).Msg("turn progress send failed")
			return
		}
		r.mu.Lock()
		r.msgID = newID
		needDelete := r.closed
		r.mu.Unlock()
		if needDelete && newID != "" {
			_ = r.adapter.DeleteProgressMessage(callCtx, r.chatID, newID)
		}
	} else {
		if err := r.adapter.EditProgressMessage(callCtx, r.chatID, msgID, clean); err != nil {
			log.Warn().Err(err).Str("platform", r.platform).Msg("turn progress edit failed")
			return
		}
	}

	if obs := llm.InferenceObserverFromContext(ctx); obs != nil {
		obs.RecordEvent("turn_progress_updated", "info",
			"updated live progress status message for long turn",
			"Relayed a concise model-authored status line to the live progress message during a long multi-step turn.",
			map[string]any{
				"action":     action,
				"platform":   r.platform,
				"step":       step,
				"elapsed_ms": elapsed.Milliseconds(),
				"text_head":  clean,
			},
		)
	}
}

// Close deletes any temporary progress message before the final reply is sent.
func (r *turnProgressRelay) Close(ctx context.Context) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.closed = true
	msgID := r.msgID
	r.msgID = ""
	r.mu.Unlock()
	if msgID == "" {
		return
	}
	callCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), turnProgressCallTimeout)
	defer cancel()
	if err := r.adapter.DeleteProgressMessage(callCtx, r.chatID, msgID); err != nil {
		log.Warn().Err(err).Str("platform", r.platform).Msg("turn progress delete failed")
	}
}

// sanitizeTurnProgressText keeps only concise, plain-language narration.
// Code fences, raw JSON objects, tool-call tags, and boundary markers are
// rejected or stripped so machine artifacts never reach the user.
func sanitizeTurnProgressText(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = progressFenceRE.ReplaceAllString(s, " ")
	s = progressTagRE.ReplaceAllString(s, " ")
	s = progressBoundaryRE.ReplaceAllString(s, " ")
	s = strings.TrimSpace(progressSpaceRE.ReplaceAllString(s, " "))
	if s == "" {
		return ""
	}
	// Reject bare JSON payloads or bracketed tool tokens.
	if (strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}")) ||
		(strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]")) {
		return ""
	}
	if len(s) > turnProgressMaxChars {
		s = strings.TrimSpace(textutil.TruncateBytes(s, turnProgressMaxChars-1)) + "…"
	}
	return s
}
