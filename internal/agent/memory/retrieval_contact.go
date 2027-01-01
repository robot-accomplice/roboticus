package memory

import (
	"context"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

// markContacted enqueues last_contacted_at bumps for the episodic/semantic memories surfaced by
// retrieval, so a recall resets their cold-demotion clock without blocking the interactive read
// path on the single SQLite writer lock. Concurrent calls coalesce into one short-lived background
// drain goroutine that exits as soon as the queue is empty.
func (mr *Retriever) markContacted(_ context.Context, evidence []Evidence) {
	if mr.store == nil || len(evidence) == 0 {
		return
	}
	mr.contactMu.Lock()
	enqueued := false
	for _, ev := range evidence {
		if ev.SourceID == "" {
			continue
		}
		if !db.TracksContact(ev.SourceTable) {
			continue
		}
		if mr.contactPending == nil {
			mr.contactPending = make(map[string]map[string]struct{}, 2)
		}
		if mr.contactPending[ev.SourceTable] == nil {
			mr.contactPending[ev.SourceTable] = make(map[string]struct{})
		}
		mr.contactPending[ev.SourceTable][ev.SourceID] = struct{}{}
		enqueued = true
	}
	if !enqueued || mr.contactRunning {
		mr.contactMu.Unlock()
		return
	}
	mr.contactRunning = true
	done := make(chan struct{})
	mr.contactDone = done
	mr.contactMu.Unlock()

	go mr.drainContacted(done)
}

func (mr *Retriever) drainContacted(done chan struct{}) {
	defer close(done)
	repo := db.NewMemoryRepository(mr.store)
	for {
		mr.contactMu.Lock()
		if len(mr.contactPending) == 0 {
			mr.contactRunning = false
			mr.contactDone = nil
			mr.contactMu.Unlock()
			return
		}
		batch := mr.contactPending
		mr.contactPending = nil
		mr.contactMu.Unlock()

		writeCtx, cancel := context.WithTimeout(context.Background(),
			time.Duration(mr.config.Settings.ContactWriteSeconds)*time.Second)
		for table, idSet := range batch {
			ids := make([]string, 0, len(idSet))
			for id := range idSet {
				ids = append(ids, id)
			}
			if err := repo.MarkContacted(writeCtx, table, ids); err != nil {
				if strings.Contains(err.Error(), "database is closed") {
					log.Debug().Err(err).Str("table", table).Int("count", len(ids)).
						Msg("memory: skipped recall contact write on closed store")
					continue
				}
				log.Warn().Err(err).Str("table", table).Int("count", len(ids)).
					Msg("memory: failed to record recall contact; cold-demotion clock not reset this turn")
			}
		}
		cancel()
	}
}

// WaitContacted blocks until any queued asynchronous recall-contact updates finish draining.
func (mr *Retriever) WaitContacted() {
	mr.contactMu.Lock()
	done := mr.contactDone
	mr.contactMu.Unlock()
	if done != nil {
		<-done
	}
}
