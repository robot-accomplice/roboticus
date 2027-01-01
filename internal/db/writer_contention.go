package db

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/textutil"
)

// Per-subsystem write accounting at the single serialized writer (Rule 14): the
// recorded state the DB-access fairness safeguard reasons about — which subsystem
// monopolizes the writer the rest of the system queues behind (the volume
// domination a per-statement slow-hold log cannot see). Keyed by the
// core.WithDBWriter tag; the writerMu/writerStats fields live on Store.

// writerStat accumulates one subsystem's writes at the serialized writer.
type writerStat struct {
	count     int64
	totalNs   int64
	maxNs     int64
	slowCount int64
}

// WriterContentionStat is a per-subsystem snapshot of writer monopolization.
type WriterContentionStat struct {
	Writer    string        `json:"writer"`
	Count     int64         `json:"count"`
	TotalHold time.Duration `json:"total_hold"`
	MaxHold   time.Duration `json:"max_hold"`
	SlowCount int64         `json:"slow_count"`
}

// slowWriteHoldThreshold is the lock-hold duration above which a single write is
// logged as a writer-contention signal (Rule 14). The write pool is ONE serialized
// connection (writeDB, SetMaxOpenConns(1)), so any statement holding it this long
// delays EVERY other subsystem's writes — including startup boot-phase and
// inference-path persistence. That monopolization is the mechanism behind the
// 2026-06-26 startup stall; surfacing it from recorded state (with the statement
// that held it) is the diagnostic foundation for the per-subsystem write-fairness
// safeguard (roadmap: db-access-fairness-writer-budget). Normal writes are
// sub-millisecond, so 250ms is well clear of steady state and not log-spammy.
const slowWriteHoldThreshold = 250 * time.Millisecond

// writeStatementTag returns a short, args-free identifier for a write statement
// (its leading verb + target), so a slow-hold log names the offending writer
// without leaking row values into logs.
func writeStatementTag(query string) string {
	const maxLen = 80
	tag := strings.Join(strings.Fields(query), " ")
	if len(tag) > maxLen {
		tag = textutil.TruncateBytes(tag, maxLen)
	}
	return tag
}

// recordWriteHold accumulates a write's lock-hold into the per-subsystem accounting
// (keyed by the core.WithDBWriter tag, "untagged" when absent) and logs a Rule-14
// contention warning when the hold crosses slowWriteHoldThreshold.
func (s *Store) recordWriteHold(ctx context.Context, held time.Duration, query string) {
	writer := core.DBWriterFromCtx(ctx)
	if writer == "" {
		writer = "untagged"
	}
	slow := held >= slowWriteHoldThreshold

	s.writerMu.Lock()
	st := s.writerStats[writer]
	if st == nil {
		st = &writerStat{}
		if s.writerStats == nil {
			s.writerStats = make(map[string]*writerStat)
		}
		s.writerStats[writer] = st
	}
	st.count++
	st.totalNs += held.Nanoseconds()
	if held.Nanoseconds() > st.maxNs {
		st.maxNs = held.Nanoseconds()
	}
	if slow {
		st.slowCount++
	}
	s.writerMu.Unlock()

	if slow {
		log.Warn().Dur("held", held).Str("writer", writer).Str("write", writeStatementTag(query)).
			Msg("slow DB write held the single serialized writer; other subsystems' writes queue behind it (writer-contention signal, Rule 14)")
	}
}

// WriterContention returns a per-subsystem snapshot of writer monopolization at the
// single serialized writer, ordered by total lock-hold (the dominant writer first).
// It is the recorded state the DB-access fairness safeguard reasons about (Rule 14).
func (s *Store) WriterContention() []WriterContentionStat {
	s.writerMu.Lock()
	defer s.writerMu.Unlock()
	out := make([]WriterContentionStat, 0, len(s.writerStats))
	for w, st := range s.writerStats {
		out = append(out, WriterContentionStat{
			Writer:    w,
			Count:     st.count,
			TotalHold: time.Duration(st.totalNs),
			MaxHold:   time.Duration(st.maxNs),
			SlowCount: st.slowCount,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].TotalHold > out[j].TotalHold })
	return out
}

// LogWriterContentionSummary logs the subsystem currently holding the single
// serialized writer the longest (Rule 14), so the per-subsystem accounting is
// visible in the log trail and not only via an in-process call. Called once per
// maintenance/hygiene cycle, so it is a low-frequency baseline, not per-write noise.
func (s *Store) LogWriterContentionSummary() {
	stats := s.WriterContention()
	if len(stats) == 0 {
		return
	}
	top := stats[0]
	log.Info().
		Str("top_writer", top.Writer).
		Int64("writes", top.Count).
		Dur("total_hold", top.TotalHold).
		Dur("max_hold", top.MaxHold).
		Int64("slow_holds", top.SlowCount).
		Int("subsystems", len(stats)).
		Msg("DB writer contention (Rule 14): subsystem holding the serialized writer the longest")
}
