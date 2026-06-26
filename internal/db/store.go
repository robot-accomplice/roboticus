package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"

	_ "modernc.org/sqlite"
)

// Store wraps a *sql.DB for SQLite access. Unlike the Rust version which uses
// Arc<Mutex<Connection>>, Go's *sql.DB is already safe for concurrent use
// and manages a connection pool internally.
type Store struct {
	// writeDB is the serialized writer pool (MaxOpenConns=1 for file-backed
	// databases): every write, DDL, transaction, and WAL checkpoint goes here so
	// writes never contend with each other into SQLITE_BUSY and the corruption
	// window stays minimal. readDB is the concurrent read pool (WAL readers).
	// For in-memory databases both fields point at one shared handle — a second
	// pool to a :memory: DSN would be a separate database.
	writeDB           *sql.DB
	readDB            *sql.DB
	dbPath            string
	onSessionArchived []func(ctx context.Context, sessionID string)
	repairMu          sync.Mutex

	// Per-subsystem write accounting at the single serialized writer (Rule 14):
	// keyed by the core.WithDBWriter tag, accumulating count + total/max lock-hold +
	// slow-hold crossings. It is the recorded state the DB-access fairness safeguard
	// reasons about — which subsystem monopolizes the writer the rest of the system
	// queues behind (the volume domination a per-statement slow-hold log cannot see).
	writerMu    sync.Mutex
	writerStats map[string]*writerStat
}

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

// OnSessionArchived registers a callback that fires after a session is archived.
// Used to trigger post-archival operations like memory summary promotion.
func (s *Store) OnSessionArchived(fn func(ctx context.Context, sessionID string)) {
	s.onSessionArchived = append(s.onSessionArchived, fn)
}

// Open creates a new Store, configures SQLite pragmas (WAL, foreign keys),
// initializes the schema, and runs any pending migrations.
//
// File permissions: the database file holds conversation history, working
// memory contents (which can include credentials or PII the agent has
// observed), graph facts, and lives alongside other sensitive artifacts
// (wallet.enc, plugin keys). Default umask on macOS is 022, which would
// leave a freshly-created SQLite file at 0644 — world-readable by any
// other user account or process on the host. Open() explicitly tightens
// the file mode to 0600 (and the parent directory to 0700 if it sits
// inside a roboticus-owned tree) on every call. The chmod is best-effort:
// if the file is owned by another user (e.g., it was created under sudo
// in a previous session) the chmod will fail with EPERM. We log a
// warning rather than failing the open so the daemon can boot and the
// operator can fix ownership manually — but the warning makes the
// security-relevant condition impossible to miss.
func Open(dbPath string) (*Store, error) {
	// Capture whether the file existed BEFORE sql.Open's lazy
	// creation — used below for the audit-log distinction between
	// "opened existing DB" and "created new DB at this path." The
	// pre-existence flag is meaningful only for on-disk paths;
	// in-memory and other special forms always read as "fresh."
	preExisted := dbPathExisted(dbPath)

	// busy_timeout 30s, not 5s: it is a MAXIMUM wait before a writer gives up
	// with SQLITE_BUSY, not a steady-state cost. Under WAL only one writer
	// proceeds at a time; on slow filesystems (Windows CI NTFS + AV scanning)
	// a queued writer can legitimately wait past 5s while checkpoints and
	// peer transactions drain — observed live as "database is locked
	// (SQLITE_BUSY)" failing a 20-goroutine concurrent-turn run that passes
	// on faster disks. An agent turn surviving a slow disk beats erroring it.
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode%%3Dwal&_pragma=foreign_keys%%3Don&_pragma=auto_vacuum%%3Dincremental&_pragma=busy_timeout%%3D30000", dbPath)

	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, core.WrapError(core.ErrDatabase, "failed to open database", err)
	}

	// Dedicated serialized writer: pin the writer pool to a single connection so
	// writes never contend with each other (SQLite already serializes writers
	// under WAL; making it explicit keeps the lock-hold window minimal and the
	// corruption window small). Reads are served from a separate concurrent pool.
	db.SetMaxOpenConns(1)
	writeDB := db

	// A second pool to a :memory: DSN would be a SEPARATE in-memory database
	// (each :memory: connection is isolated), so in-memory shares one handle and
	// the split applies only to file-backed databases.
	readDB := writeDB
	if !isInMemoryPath(dbPath) {
		rdb, rerr := sql.Open("sqlite", dsn)
		if rerr != nil {
			_ = db.Close()
			return nil, core.WrapError(core.ErrDatabase, "failed to open read pool", rerr)
		}
		rdb.SetMaxOpenConns(4)
		readDB = rdb
	}

	s := &Store{writeDB: writeDB, readDB: readDB, dbPath: dbPath, writerStats: make(map[string]*writerStat)}
	if err := s.pingPools(); err != nil {
		repaired, repairErr := s.maybeRepairDerivedCorruption(context.Background(), err)
		if repairErr != nil {
			_ = s.Close()
			return nil, core.WrapError(core.ErrDatabase, "failed to ping database", repairErr)
		}
		if !repaired {
			_ = s.Close()
			return nil, core.WrapError(core.ErrDatabase, "failed to ping database", err)
		}
		if err := s.pingPools(); err != nil {
			_ = s.Close()
			return nil, core.WrapError(core.ErrDatabase, "failed to ping database after derived repair", err)
		}
	}

	if err := s.runStartupStepWithDerivedRepair(context.Background(), s.initSchema); err != nil {
		_ = s.Close()
		return nil, err
	}

	if err := s.runStartupStepWithDerivedRepair(context.Background(), s.runMigrations); err != nil {
		_ = s.Close()
		return nil, err
	}

	if err := s.runStartupStepWithDerivedRepair(context.Background(), s.ensureOptionalColumns); err != nil {
		_ = s.Close()
		return nil, err
	}
	if err := s.runStartupStepWithDerivedRepair(context.Background(), func() error {
		return s.ensureMemoryFTSBackfilled(context.Background())
	}); err != nil {
		_ = s.Close()
		return nil, err
	}
	if _, err := s.maybeRepairDerivedCorruption(context.Background(), fmt.Errorf("database disk image is malformed")); err != nil {
		_ = s.Close()
		return nil, err
	}

	// Tighten permissions on the DB file and (best-effort) the parent
	// directory. Done AFTER schema init so we know SQLite has actually
	// created the file (sql.Open is lazy — the file may not exist until
	// the first statement runs).
	tightenDatabasePermissions(dbPath)

	// Audit trail: distinguish "opened existing DB" from "created new
	// DB on disk." The latter is the silent-default-creation pattern
	// that produced the v1.0.5 rogue-roboticus.db report — when an
	// invocation fell through to defaults and materialized a fresh
	// SQLite file at ~/.roboticus/roboticus.db without anyone asking.
	// We surface the warning in three places: zerolog Warn (post-hoc
	// triage), the system-warnings collector (dashboard banner + boot
	// prompt), and stderr (the operator running the command sees it).
	if !preExisted && dbPath != "" && dbPath != ":memory:" && dbPath != "file::memory:" {
		log.Warn().
			Str("path", dbPath).
			Msg("database created (no prior file existed at this path) — verify this is the intended database for this invocation; ambient creation at a default path may indicate a missing or unloaded config")
		core.AddSystemWarning(core.SystemWarning{
			Code:     core.WarningCodeDatabaseCreatedAtPath,
			Title:    "New database created on disk",
			Detail:   "A new SQLite database was just created at " + dbPath + ". If this isn't the database you expected this invocation to use, the most common cause is a missing or unloaded config file (the daemon falls back to defaults that point at ~/.roboticus/roboticus.db).",
			Remedy:   "Verify ~/.roboticus/roboticus.toml exists and sets [database] path = correctly. If you were running under sudo or a wrapper script, check that HOME / ROBOTICUS_CONFIG propagated to the daemon process.",
			Severity: core.SystemWarningSeverityHigh,
		})
	} else {
		log.Info().Str("path", dbPath).Msg("database opened")
	}
	return s, nil
}

// dbPathExisted reports whether the file at dbPath was on disk before
// sql.Open's lazy creation. Used by Open() to log "created new" vs
// "opened existing" — the audit trail that lets operators spot
// ambient creation of the wrong database.
//
// In-memory and other non-file DB paths return true (no creation
// happens for them so the "created new" warning would be wrong).
func dbPathExisted(dbPath string) bool {
	if dbPath == "" || dbPath == ":memory:" || dbPath == "file::memory:" {
		return true
	}
	_, err := os.Stat(dbPath)
	return err == nil
}

// tightenDatabasePermissions sets restrictive POSIX mode on the SQLite
// database file and its sidecar files (-wal and -shm, used by WAL mode).
// Best-effort: any chmod failure (e.g., file owned by another user from a
// previous sudo invocation) is logged as a warning rather than failing
// the daemon boot. The warning is loud enough that an operator can spot
// and remediate it without the daemon being blocked from running.
//
// In-memory databases (`:memory:` and the file::memory: variants) have
// no on-disk file to chmod and are skipped silently.
func tightenDatabasePermissions(dbPath string) {
	if dbPath == "" || dbPath == ":memory:" || dbPath == "file::memory:" {
		return
	}

	// Main DB file. WAL mode also creates `<path>-wal` and `<path>-shm`
	// alongside it; both can hold uncommitted page data and warrant the
	// same protection.
	for _, path := range []string{dbPath, dbPath + "-wal", dbPath + "-shm"} {
		if _, err := os.Stat(path); err != nil {
			// Sidecar files only exist while WAL is active; absence is normal.
			continue
		}
		if err := os.Chmod(path, 0o600); err != nil {
			log.Warn().
				Err(err).
				Str("path", path).
				Msg("could not tighten database file permissions; check file ownership (chown to current user)")
		}
	}

	// Parent directory: 0700 prevents directory traversal from other
	// users. We only tighten the immediate parent; we don't walk further
	// up because the user may have intentionally placed the dataDir
	// under a wider-permission tree (e.g., a shared workspace dir).
	if dir := filepath.Dir(dbPath); dir != "" && dir != "." && dir != "/" {
		if err := os.Chmod(dir, 0o700); err != nil {
			// Directory chmod is informational only — failures are common
			// when the parent dir is owned by a different user (e.g.,
			// /tmp). Log at debug to avoid noise.
			log.Debug().
				Err(err).
				Str("dir", dir).
				Msg("could not tighten database parent directory permissions")
		}
	}
}

// Close closes both connection pools. For an in-memory store the read and write
// handles are the same; close it once.
func (s *Store) Close() error {
	werr := s.writeDB.Close()
	if s.readDB != nil && s.readDB != s.writeDB {
		if rerr := s.readDB.Close(); rerr != nil && werr == nil {
			werr = rerr
		}
	}
	return werr
}

// Stats returns writer-pool connection statistics (the contention-relevant pool).
func (s *Store) Stats() sql.DBStats {
	return s.writeDB.Stats()
}

// pingPools verifies connectivity on both pools (one ping for in-memory, where
// the handles are shared).
func (s *Store) pingPools() error {
	if err := s.writeDB.Ping(); err != nil {
		return err
	}
	if s.readDB != nil && s.readDB != s.writeDB {
		return s.readDB.Ping()
	}
	return nil
}

// isInMemoryPath reports whether dbPath denotes an in-memory database, for which
// the read and write pools must share a single handle (a second connection to a
// :memory: DSN would be a separate database).
func isInMemoryPath(dbPath string) bool {
	return dbPath == "" || dbPath == ":memory:" || dbPath == "file::memory:" ||
		strings.Contains(dbPath, "mode=memory")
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
		tag = tag[:maxLen]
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

// ExecContext executes a query without returning rows on the single serialized
// writer, recording the lock-hold duration and logging writer-contention signals
// (Rule 14): a long hold here stalls every other subsystem's writes.
func (s *Store) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	start := time.Now()
	res, err := s.writeDB.ExecContext(ctx, query, args...)
	s.recordWriteHold(ctx, time.Since(start), query)
	if err == nil {
		return res, nil
	}
	repaired, repairErr := s.maybeRepairDerivedCorruption(ctx, err)
	if repairErr != nil {
		return nil, repairErr
	}
	if !repaired {
		return nil, err
	}
	return s.writeDB.ExecContext(ctx, query, args...)
}

func (s *Store) runStartupStepWithDerivedRepair(ctx context.Context, step func() error) error {
	err := step()
	if err == nil {
		return nil
	}
	repaired, repairErr := s.maybeRepairDerivedCorruption(ctx, err)
	if repairErr != nil {
		return repairErr
	}
	if !repaired {
		return err
	}
	return step()
}

// QueryContext executes a read on the concurrent read pool. Committed writes are
// visible: a fresh WAL read transaction sees the latest commit. Reads that must
// observe a transaction's UNCOMMITTED writes use the *sql.Tx handle directly, not
// this method.
func (s *Store) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return s.readDB.QueryContext(ctx, query, args...)
}

// QueryRowContext executes a single-row read on the concurrent read pool. See
// QueryContext on read-your-writes visibility.
func (s *Store) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return s.readDB.QueryRowContext(ctx, query, args...)
}

// Ping verifies both connection pools are alive.
func (s *Store) Ping() error {
	return s.pingPools()
}

// TruncateAllData deletes all rows from every data table, preserving schema_version.
func (s *Store) TruncateAllData() error {
	tables := []string{
		"session_messages", "turns", "tool_calls", "policy_decisions",
		"working_memory", "episodic_memory", "semantic_memory",
		"procedural_memory", "relationship_memory", "knowledge_facts",
		"tasks", "cron_runs", "cron_jobs",
		"transactions", "service_requests", "revenue_opportunities", "revenue_feedback",
		"inference_costs",
		"identity", "os_personality_history", "metric_snapshots",
		"discovered_agents", "paired_devices", "skills", "delivery_queue",
		"approval_requests", "plugins", "embeddings", "sub_agents",
		"context_checkpoints", "hippocampus", "turn_feedback",
		"context_snapshots", "model_selection_events", "shadow_routing_predictions",
		"abuse_events", "learned_skills", "memory_index", "consolidation_log",
		"hygiene_log", "pipeline_traces", "react_traces",
		"heartbeat_task_results",
		"agency_decisions", "agency_evaluations",
		"agent_tasks", "task_steps", "task_events", "agent_delegation_outcomes",
		"sessions",
	}

	return s.InTx(context.Background(), func(tx *sql.Tx) error {
		// Rebuild FTS index.
		if _, err := tx.Exec("DELETE FROM memory_fts"); err != nil {
			// FTS table may not exist in all configurations; ignore.
			_ = err
		}

		for _, t := range tables {
			if _, err := tx.Exec("DELETE FROM " + t); err != nil {
				return core.WrapError(core.ErrDatabase, fmt.Sprintf("failed to truncate %s", t), err)
			}
		}
		return nil
	})
}

// InTx executes fn within a transaction. If fn returns an error, the
// transaction is rolled back; otherwise it is committed.
func (s *Store) InTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.writeDB.BeginTx(ctx, nil)
	if err != nil {
		return core.WrapError(core.ErrDatabase, "failed to begin transaction", err)
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	if err := tx.Commit(); err != nil {
		return core.WrapError(core.ErrDatabase, "failed to commit transaction", err)
	}
	return nil
}
