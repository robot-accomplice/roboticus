package daemon

import (
	"errors"
	"fmt"

	"roboticus/internal/channel"
	"roboticus/internal/schedule"
)

// silentRunInstruction tells a silent job's agent how to say "nothing to report" so the daemon can
// tell that apart from a finding.
var silentRunInstruction = fmt.Sprintf(
	"\n\nIf nothing needs the principal's attention, reply with exactly %s and nothing else.", schedule.QuietReply)

// cronPrompt is the task text the pipeline gets for a job. A silent job gets the quiet-reply
// instruction; any other job is unchanged.
func cronPrompt(job *schedule.CronJob, content string) string {
	if job.Silent {
		return content + silentRunInstruction
	}
	return content
}

// deliverCronOutcome delivers a job's outcome. A silent job whose outcome is quiet is not
// delivered; it returns schedule.ErrQuietRun so the worker records a quiet run. A disabled delivery
// is not an error.
func deliverCronOutcome(dq *channel.DeliveryQueue, job *schedule.CronJob, content string) error {
	if job.Silent && schedule.IsQuietOutcome(content) {
		return schedule.ErrQuietRun
	}
	if content == "" {
		return nil
	}
	if err := enqueueCronOutcomeForDelivery(dq, job, content); err != nil && !errors.Is(err, errCronDeliveryDisabled) {
		return err
	}
	return nil
}
