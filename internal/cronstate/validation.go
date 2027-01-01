package cronstate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"roboticus/internal/db"
)

// agentSentinelDefault is the legacy placeholder agent_id that earlier create
// paths wrote when no agent was specified. It is not a registered agent, so the
// revived scheduler would run such a job as a non-existent agent. It is
// normalized to the configured agent at creation time.
const agentSentinelDefault = "default"

// normalizeAgentID resolves the agent_id a cron job should be created with.
// Cron jobs run as the configured primary agent; an empty or sentinel "default"
// agent_id, or one that does not match the configured agent, is normalized to
// the configured agent so the job runs as a real, registered agent. With no
// configured agent supplied the original value is preserved.
func normalizeAgentID(agentID, configuredAgentID string) string {
	agentID = strings.TrimSpace(agentID)
	configuredAgentID = strings.TrimSpace(configuredAgentID)
	if configuredAgentID == "" {
		return agentID
	}
	if agentID == "" || agentID == agentSentinelDefault || agentID != configuredAgentID {
		return configuredAgentID
	}
	return agentID
}

func ValidateDeliveryTarget(mode, channel, recipient string) string {
	mode = strings.TrimSpace(strings.ToLower(mode))
	channel = strings.TrimSpace(channel)
	recipient = strings.TrimSpace(recipient)
	if mode == "" || mode == "none" {
		return ""
	}
	if mode != "push" {
		return "unsupported delivery_mode; use push or none"
	}
	return undeliverablePushIssue(mode, channel, recipient)
}

func ValidateJobDeliveryUpdate(ctx context.Context, store db.Querier, id string, update DeliveryUpdate) error {
	if store == nil {
		return errors.New("cron database unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var mode, channel, recipient string
	if err := store.QueryRowContext(ctx,
		`SELECT COALESCE(delivery_mode, 'none'), COALESCE(delivery_channel, ''), COALESCE(delivery_recipient, '')
		   FROM cron_jobs WHERE id = ?`, strings.TrimSpace(id)).Scan(&mode, &channel, &recipient); err != nil {
		return err
	}
	if update.Mode != nil {
		mode = *update.Mode
	}
	if update.Channel != nil {
		channel = *update.Channel
	}
	if update.Recipient != nil {
		recipient = *update.Recipient
	}
	if issue := ValidateDeliveryTarget(mode, channel, recipient); issue != "" {
		return fmt.Errorf("%w: %s", ErrInvalidDeliveryTarget, issue)
	}
	return nil
}

func undeliverablePushIssue(mode, channel, recipient string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "none") || strings.TrimSpace(mode) == "" {
		return ""
	}
	if strings.TrimSpace(channel) == "" {
		return "missing delivery_channel"
	}
	if strings.EqualFold(strings.TrimSpace(channel), "api") {
		return "delivery_channel=api is not an outbound push channel"
	}
	if strings.TrimSpace(recipient) == "" {
		return "missing delivery_recipient"
	}
	return ""
}
