// Code organization: part of package daemon. Backs agent.UserInformer: the ReAct loop's only
// channel back to the user mid-run, used by the turn-ceiling continuation ask.
package daemon

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/channel"
	"roboticus/internal/session"
)

// turnInformer delivers a mid-run message to the session's origin channel. It enqueues on the
// delivery queue rather than sending inline: the loop is BLOCKED waiting on the operator's answer
// when it informs, so a slow channel send must not add itself to that wait.
type turnInformer struct {
	router   *channel.Router
	platform string
	chatID   string
}

func (t turnInformer) Inform(_ context.Context, message string) {
	if t.router == nil || message == "" {
		return
	}
	t.router.DeliveryQueue().Enqueue(t.platform, t.chatID, message)
	log.Info().Str("platform", t.platform).Str("chat", t.chatID).Msg("delivered in-flight notice to the user")
}

// informerForSession returns the informer for a session's origin channel, or nil when the run has
// no channel to speak on (an API session, a cron trigger, a benchmark). A nil informer is the
// signal that the run is UNATTENDED: the loop then enforces the turn ceiling immediately instead of
// blocking on a continuation decision nobody is there to make.
func informerForSession(router *channel.Router, sess *session.Session) agent.UserInformer {
	if router == nil || sess == nil {
		return nil
	}
	platform, chatID, ok := strings.Cut(sess.ScopeKey, ":")
	if !ok || platform == "" || chatID == "" {
		return nil
	}
	return turnInformer{router: router, platform: platform, chatID: chatID}
}
