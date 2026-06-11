package pipeline

import (
	"context"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

func (p *Pipeline) persistDirectAssistantMessage(ctx context.Context, sess *Session, content string) {
	if p.store == nil || sess == nil || strings.TrimSpace(content) == "" {
		return
	}
	topicTag := p.deriveTopicTag(sess, content)
	if _, err := p.store.ExecContext(ctx,
		`INSERT INTO session_messages (id, session_id, role, content, topic_tag)
		 VALUES (?, ?, 'assistant', ?, ?)`,
		db.NewID(), sess.ID, content, topicTag,
	); err != nil {
		log.Error().Err(err).Str("session", sess.ID).Msg("failed to store direct assistant message")
		return
	}
	sess.AddAssistantMessageWithTopic(content, nil, topicTag)
}
