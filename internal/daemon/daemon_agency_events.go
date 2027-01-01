package daemon

import (
	"context"
	"strings"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/db"

	"github.com/rs/zerolog/log"
)

const defaultPresenceAwayThreshold = 30 * time.Minute

// shouldTriggerPresenceArrival reports whether recognizing person at now
// represents a genuine arrival transition (either first sighting, a different
// recognized person, or return after >= defaultPresenceAwayThreshold away).
func shouldTriggerPresenceArrival(prevName string, prevSeen time.Time, person string, now time.Time) bool {
	person = strings.TrimSpace(person)
	if person == "" {
		return false
	}
	if prevName == "" || prevSeen.IsZero() {
		return true
	}
	if !strings.EqualFold(prevName, person) {
		return true
	}
	return now.Sub(prevSeen) >= defaultPresenceAwayThreshold
}

// triggerAgencyOnEvent wakes the agency contemplation loop immediately on a
// world-state transition (such as presence arrival, A2A peer completion, or
// incoming mail/calendar lead-in) between dreaming passes. Coalesces safely
// onto agencyTriggerCh and records an RCA event when a store is wired.
func (d *Daemon) triggerAgencyOnEvent(source, detail string) bool {
	if d == nil || d.agencyTriggerCh == nil || d.stopping.Load() {
		return false
	}
	cfg := d.currentConfig()
	if cfg == nil || !cfg.Agency.Enabled || cfg.Agency.Paused {
		return false
	}
	select {
	case d.agencyTriggerCh <- struct{}{}:
		log.Info().
			Str("event", "agency_event_trigger").
			Str("source", source).
			Str("detail", detail).
			Msg("agency: queued initiative evaluation from world-state event")
		if source == "a2a_peer" {
			d.publishPresenceEmotion("surprised", detail, 3500)
		}
		if d.store != nil {
			repo := db.NewAgencyCommitmentRepository(d.store)
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = repo.RecordInitiativeEvent(ctx, core.AgencyInitiativeEvent{
				TriggerSource: source,
				ActionClass:   "event_wake",
				Outcome:       "queued",
			})
			cancel()
		}
		return true
	default:
		return false
	}
}
