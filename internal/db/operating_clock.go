package db

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"
)

const (
	// OperatingTimeSettingKey is the runtime_settings key holding cumulative
	// daemon operating seconds (KOP-198).
	OperatingTimeSettingKey = "operating_time_seconds"
	// DefaultOperatingClockTick is how often the daemon flushes elapsed
	// operating time to state.db.
	DefaultOperatingClockTick = time.Minute
	operatingClockFlushCap    = 3 * time.Second
)

// OperatingTimeSeconds returns the persisted cumulative operating time in
// seconds from runtime_settings, or 0 when unset or unavailable.
func OperatingTimeSeconds(ctx context.Context, q Querier) float64 {
	if q == nil {
		return 0
	}
	var raw string
	err := q.QueryRowContext(ctx,
		`SELECT value FROM runtime_settings WHERE key = ?`,
		OperatingTimeSettingKey,
	).Scan(&raw)
	if err != nil {
		return 0
	}
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || v < 0 {
		return 0
	}
	return v
}

// AdvanceOperatingTime atomically adds delta to the persisted monotonic
// operating-time counter and returns the updated total in seconds. Non-positive
// deltas are ignored so the clock can never move backward.
func AdvanceOperatingTime(ctx context.Context, store *Store, delta time.Duration) (float64, error) {
	if store == nil || delta <= 0 {
		return OperatingTimeSeconds(ctx, store), nil
	}
	inc := delta.Seconds()
	// Single atomic UPSERT so concurrent callers cannot lose an increment.
	_, execErr := store.ExecContext(ctx,
		`INSERT INTO runtime_settings (key, value, updated_at)
		 VALUES (?, printf('%.6f', ?), datetime('now'))
		 ON CONFLICT(key) DO UPDATE SET
		     value = printf('%.6f', MAX(0.0, CAST(runtime_settings.value AS REAL)) + ?),
		     updated_at = datetime('now')`,
		OperatingTimeSettingKey, inc, inc,
	)
	if execErr != nil {
		return 0, fmt.Errorf("advance operating time: %w", execErr)
	}
	return OperatingTimeSeconds(ctx, store), nil
}

// RunOperatingClock advances the persistent operating-time counter on each tick
// while ctx is active, and flushes the final partial interval on cancellation.
func RunOperatingClock(ctx context.Context, store *Store, tick time.Duration) {
	if store == nil {
		return
	}
	if tick <= 0 {
		tick = DefaultOperatingClockTick
	}
	ticker := time.NewTicker(tick)
	defer ticker.Stop()
	last := time.Now()
	flush := func(flushCtx context.Context) {
		now := time.Now()
		delta := now.Sub(last)
		last = now
		if delta <= 0 {
			return
		}
		if _, err := AdvanceOperatingTime(flushCtx, store, delta); err != nil {
			log.Debug().Err(err).Msg("operating clock: flush failed")
		}
	}
	for {
		select {
		case <-ctx.Done():
			flushCtx, cancel := context.WithTimeout(context.Background(), operatingClockFlushCap)
			flush(flushCtx)
			cancel()
			return
		case <-ticker.C:
			flush(ctx)
		}
	}
}

// OperatingAgeDaysSQL returns a SQL expression yielding a memory row's age in
// days. When the operating clock is active (nowOpSec > 0), rows stamped with
// operating_age_sec measure elapsed operating days against nowOpSec (ignoring
// time spent powered off); unstamped rows (NULL) or runs before the clock has
// ticked fall back to wall-clock julianday('now') - julianday(wallCol).
func OperatingAgeDaysSQL(opCol, wallCol string, nowOpSec float64) string {
	if nowOpSec <= 0 {
		return fmt.Sprintf("MAX(0.0, julianday('now') - julianday(%s))", wallCol)
	}
	return fmt.Sprintf(
		"CASE WHEN %s IS NOT NULL THEN MAX(0.0, (%.6f - %s) / 86400.0) ELSE MAX(0.0, julianday('now') - julianday(%s)) END",
		opCol, nowOpSec, opCol, wallCol,
	)
}
