// Code organization: TEMPORARY capability-denial guard de-fang, isolated in its
// own file so it can be deleted wholesale when the termination soak completes.
package pipeline

import "github.com/rs/zerolog/log"

// observeCapabilityDenialWouldFire records a capability-denial guard hit WITHOUT
// repressing the answer. The capability-denial retry over-fires on honest "the
// data isn't there / I can't do this specific thing" reports (recorded: 60 fires
// in 33 days on prod, dominated by the autonomy loop's working-memory inspection;
// ~17% exhausted into canned non-answers). Per the shaping-over-guards thesis a
// grounded-but-repressive retry is the wrong instrument here, so during the
// termination soak these branches log the would-fire and pass the model's honest
// answer through. If the soak shows no regression, these branches and this file
// are deleted; if it regresses, this is reverted. See the capability-denial guard
// termination dissection.
func observeCapabilityDenialWouldFire(reason string) {
	log.Warn().Str("guard", "execution_truth").Str("would_fire", reason).
		Msg("capability-denial guard de-fanged (observe-only; honest answer passed through, not retried)")
}
