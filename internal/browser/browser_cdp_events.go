package browser

import (
	"context"
	"encoding/json"
	"fmt"
	"roboticus/internal/textutil"
	"time"

	"github.com/rs/zerolog/log"
)

// browserNotice records something the PAGE did on its own initiative that the agent
// would otherwise never observe: a JavaScript dialog the framework auto-answered, or
// a download it refused. Notices are drained into the next browser_read_page so the
// event becomes recorded state the agent can reason about, rather than a silent
// swallow (a dismissed "Submit this application?" that nobody reports reads to the
// agent as a click that simply did nothing).
type browserNotice struct {
	Kind   string
	Detail string
}

// maxBrowserNotices bounds the buffer so a page looping on dialogs cannot grow it
// without limit; the oldest are dropped.
const maxBrowserNotices = 20

// dialogHandleTimeout bounds the answer round-trip. A dialog blocks the renderer, so
// this must not inherit a long action timeout.
const dialogHandleTimeout = 10 * time.Second

func (b *Browser) addNotice(kind, detail string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.notices = append(b.notices, browserNotice{Kind: kind, Detail: detail})
	if len(b.notices) > maxBrowserNotices {
		// RCA-3 / fail-loud: notices carry exactly the page events that explain a silent no-op --
		// a dismissed confirm() ("Submit this application?"), a refused download, a followed tab.
		// Evicting the oldest with a bare reslice made a dropped notice invisible, unlike the CDP
		// event queue (cdp_session.go) which logs loudly when it drops a handled event. Say so: an
		// evicted notice may be the one that explains why an actuation appeared to do nothing.
		dropped := b.notices[0]
		b.notices = b.notices[len(b.notices)-maxBrowserNotices:]
		log.Warn().Str("kind", dropped.Kind).Str("detail", dropped.Detail).Int("cap", maxBrowserNotices).
			Msg("browser: notice buffer full, dropped the oldest UNREAD page notice; it will not reach the agent's next read (a dismissed dialog or refused download may go unexplained)")
	}
}

// drainNotices returns and clears the pending notices.
func (b *Browser) drainNotices() []browserNotice {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := b.notices
	b.notices = nil
	return out
}

// handleCdpEvent routes CDP events the page raises on its own. Registered on every
// session the browser attaches (initial connect and each followed tab).
// The handler is bound to the session that RAISED the event, never to "whatever session is
// current now". A tab-follow swaps b.session while the old tab's dispatch goroutine is still
// draining: resolving the session at answer time sent Page.handleJavaScriptDialog to the NEW tab
// (which has no dialog, so it errors) and left the OLD tab's modal unanswered -- wedging a page
// the agent may switch back to, with no notice recorded.
func (b *Browser) handleCdpEventFor(sess *CdpSession, method string, params json.RawMessage) {
	switch method {
	case "Page.javascriptDialogOpening":
		b.answerJavaScriptDialog(sess, params)
	case "Page.downloadWillBegin":
		b.noteDownload(params)
	}
}

// answerJavaScriptDialog answers a modal dialog so the renderer is never left
// blocked. An unanswered alert/confirm/prompt/beforeunload freezes the page: every
// subsequent Runtime.evaluate (read_page, click, type) hangs until the action
// timeout, which presents as a mysteriously dead browser.
//
// Policy is deliberately asymmetric:
//   - alert: the only button is OK, so accepting IS dismissing. Accept.
//   - beforeunload: accepting means "leave the page". Accept, or navigation away
//     from a dirty form blocks forever.
//   - confirm / prompt: accepting is a DECISION that may be irreversible ("Delete
//     this?", "Submit application?"). The framework must not silently answer yes on
//     the operator's behalf, so these are dismissed and surfaced; the agent can then
//     take the action deliberately through a real control.
func (b *Browser) answerJavaScriptDialog(sess *CdpSession, params json.RawMessage) {
	var p struct {
		Type    string `json:"type"`
		Message string `json:"message"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		log.Warn().Err(err).Msg("browser: could not decode javascript dialog event")
	}
	accept := p.Type == "alert" || p.Type == "beforeunload"

	if sess == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), dialogHandleTimeout)
	defer cancel()
	if _, err := sess.SendCommand(ctx, "Page.handleJavaScriptDialog", map[string]any{"accept": accept}); err != nil {
		// Leaving it unanswered wedges the page, so this is loud.
		log.Error().Err(err).Str("type", p.Type).Msg("browser: FAILED to answer javascript dialog; page may be blocked")
		return
	}

	disposition := "dismissed"
	if accept {
		disposition = "accepted"
	}
	detail := fmt.Sprintf("%s dialog %s by policy: %q", p.Type, disposition, truncateNotice(p.Message))
	log.Info().Str("type", p.Type).Str("disposition", disposition).Str("message", truncateNotice(p.Message)).
		Msg("browser: answered javascript dialog")
	b.addNotice("dialog", detail)
}

// noteDownload records a download the page initiated. Download behavior is set to
// deny on connect, so this is a refusal: the agent is told a download was attempted
// and blocked rather than silently getting nothing.
func (b *Browser) noteDownload(params json.RawMessage) {
	var p struct {
		URL               string `json:"url"`
		SuggestedFilename string `json:"suggestedFilename"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		log.Warn().Err(err).Msg("browser: could not decode download event")
	}
	detail := fmt.Sprintf("download refused by policy: %q from %s", truncateNotice(p.SuggestedFilename), truncateNotice(p.URL))
	log.Warn().Str("file", p.SuggestedFilename).Str("url", p.URL).Msg("browser: download attempt refused")
	b.addNotice("download", detail)
}

func truncateNotice(s string) string {
	const maxLen = 200
	if len(s) > maxLen {
		return textutil.TruncateBytes(s, maxLen) + "..."
	}
	return s
}

// registerSessionEvents wires the event handler and the page-initiative CDP policy
// onto a freshly attached session. Called for the initial connect AND for every tab
// the browser follows, so a followed tab is not left without dialog handling.
func (b *Browser) registerSessionEvents(ctx context.Context, sess *CdpSession) {
	// Closure binds THIS session, so the answer always goes back to the tab that asked.
	sess.SetEventHandler(func(method string, params json.RawMessage) {
		b.handleCdpEventFor(sess, method, params)
	})
	// Refuse drive-by downloads: an agent-driven browser must not write files to disk
	// because a page asked. The attempt is surfaced as a notice instead.
	if _, err := sess.SendCommand(ctx, "Browser.setDownloadBehavior", map[string]any{"behavior": "deny"}); err != nil {
		log.Warn().Err(err).Msg("browser: could not set download behavior (downloads may not be refused)")
	}
}
