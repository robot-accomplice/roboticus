// scratchpad.go implements task-scoped scratchpads: the agent's externalized working memory for
// multi-stage work (GH KOP-22 (#253)).
//
// What a scratchpad is FOR: a multi-stage run accumulates a plan, intermediate findings, partial
// state, and link maps. Carrying all of that in the turn context bloats every subsequent turn, and
// context bloat degrades cognition. A scratchpad holds the payload durably so the context can carry
// a POINTER and the agent can re-read or re-derive on demand.
//
// What a scratchpad is NOT: it is neither a durable semantic fact (recall_memory) nor durable
// structure (the agent vault knowledge graph). It is EPHEMERAL task state with a defined death:
// created against a task, expired when that task's context ends, then archived and eventually
// distilled. Confusing the three is what turns a memory system into a landfill.
//
// Lifecycle: active -> archived (forensic) -> distilled -> husk reclaimed.
//
// The isolation between the first two states is STRUCTURAL, not conditional: archiving MOVES the
// row out of working_memory into scratchpad_archive. See Archive.
package memory

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"roboticus/internal/db"
	"roboticus/internal/redact"

	"github.com/rs/zerolog/log"
)

// EntryScratchpad is the working_memory entry_type for a live scratchpad. It matches the CHECK
// constraint in migration 092_scratchpad_working_memory.sql.
const EntryScratchpad = "scratchpad"

// scratchpadImportance keeps live pads above routine notes but below the plan and unresolved
// questions that define what the task IS: a pad is the task's scratch surface, not its objective.
const scratchpadImportance = 6

// Scratchpad is one live entry on a task's scratch surface.
type Scratchpad struct {
	ID        string
	SessionID string
	TaskID    string
	Content   string
	Tags      []string
	CreatedAt time.Time
}

// ArchivedScratchpad is a pad that has left active duty. It is a forensic document: a pad from a
// failed multi-stage run is the recorded state needed to root-cause that failure, which is why
// expiry archives rather than deletes.
type ArchivedScratchpad struct {
	ID           string
	SessionID    string
	TaskID       string
	Content      string
	Tags         []string
	State        string // "archived" (body intact) or "distilled" (wisdom routed out; husk reclaimable)
	Reason       string
	CreatedAt    time.Time
	ArchivedAt   time.Time
	Distillation string // JSON record of WHERE the distilled wisdom went, so it can be audited
}

// Archive states.
const (
	ScratchpadArchived  = "archived"
	ScratchpadDistilled = "distilled"
)

// Write records an entry on a task's scratchpad. Tags are the MARKING primitive and the query
// filter at once: the mark that classifies a pad on the way in is the same handle that selects it
// on the way out, so classification and retrieval cannot drift apart.
func (mm *Manager) WriteScratchpad(ctx context.Context, sessionID, taskID, content string, tags []string) (string, error) {
	if mm.store == nil {
		return "", nil
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(taskID) == "" {
		return "", fmt.Errorf("scratchpad: session_id and task_id are required (a pad with no task has no death)")
	}
	if strings.TrimSpace(content) == "" {
		return "", fmt.Errorf("scratchpad: refusing to record empty content")
	}
	// Credentials are scrubbed HERE, at the sink, not at the callers. A pad body is durable, is read
	// back into later turns, and can be promoted into permanent semantic_memory by distillation, so a
	// key the agent read off a page and parked would outlive the task that saw it. Doing it at the
	// sink is the point: every present and future caller is covered without any of them remembering.
	// Identity is deliberately NOT scrubbed -- see the directional note in internal/redact.
	if safe, found := redact.Credentials(content); len(found) > 0 {
		log.Warn().Str("task_id", taskID).Strs("kinds", found).
			Msg("scratchpad: credentials scrubbed from pad content before durable write")
		content = safe
	}
	id := db.NewID()
	if _, err := mm.store.ExecContext(ctx,
		`INSERT INTO working_memory (id, session_id, task_id, entry_type, content, importance, tags)
		 VALUES (?, ?, ?, ?, ?, ?, ?)`,
		id, sessionID, taskID, EntryScratchpad, content, scratchpadImportance, marshalTags(tags),
	); err != nil {
		return "", fmt.Errorf("scratchpad: write: %w", err)
	}
	return id, nil
}

// ReadScratchpad returns a task's LIVE pad entries, oldest-first so the working surface reads in
// the order it was built. Passing tags filters to entries carrying ALL of them.
func (mm *Manager) ReadScratchpad(ctx context.Context, sessionID, taskID string, tags []string) ([]Scratchpad, error) {
	if mm.store == nil || sessionID == "" || taskID == "" {
		return nil, nil
	}
	rows, err := mm.store.QueryContext(ctx,
		`SELECT id, session_id, COALESCE(task_id, ''), content, COALESCE(tags, ''), created_at
		   FROM working_memory
		  WHERE session_id = ? AND task_id = ? AND entry_type = ?
		  ORDER BY created_at ASC, rowid ASC`,
		sessionID, taskID, EntryScratchpad,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []Scratchpad
	for rows.Next() {
		var p Scratchpad
		var rawTags, createdAt string
		if err := rows.Scan(&p.ID, &p.SessionID, &p.TaskID, &p.Content, &rawTags, &createdAt); err != nil {
			return nil, err
		}
		p.Tags = unmarshalTags(rawTags)
		p.CreatedAt = parseSQLiteTime(createdAt)
		if !hasAllTags(p.Tags, tags) {
			continue
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Archive moves a task's live pad entries into the forensic archive and returns how many moved.
//
// The MOVE is the point. The requirement is that an archived pad can never pollute a live turn --
// it must be absent from ordinary retrieval, search, and context assembly, and reachable only by an
// explicit forensic query naming its run or task. Expressing that as a `lifecycle = 'active'`
// predicate would mean adding it to every present and future reader of working_memory, and one
// forgotten WHERE clause silently drags a stale plan from a previous run into today's context --
// exactly the failure this feature exists to prevent. Moving the row makes the guarantee structural:
// there is nothing left for a live reader to find.
//
// It is a transaction because a half-archived pad is worse than either end state: the row would be
// live and forensic at once, or lost from both.
func (mm *Manager) ArchiveScratchpad(ctx context.Context, sessionID, taskID, reason string) (int, error) {
	if mm.store == nil || sessionID == "" || taskID == "" {
		return 0, nil
	}
	pads, err := mm.ReadScratchpad(ctx, sessionID, taskID, nil)
	if err != nil {
		return 0, err
	}
	if len(pads) == 0 {
		return 0, nil
	}
	// InTx is the store's single transaction chokepoint: it carries the serialized-writer
	// admission and lock-hold accounting, which a raw BeginTx would bypass. state.db is always
	// contended, so an unaccounted transaction hold is invisible exactly when it matters.
	if err := mm.store.InTx(ctx, func(tx *sql.Tx) error {
		for _, p := range pads {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO scratchpad_archive (id, session_id, task_id, content, tags, state, reason, created_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
				p.ID, p.SessionID, p.TaskID, p.Content, marshalTags(p.Tags), ScratchpadArchived, reason,
				p.CreatedAt.UTC().Format(sqliteTimeLayout),
			); err != nil {
				return fmt.Errorf("scratchpad: archive insert: %w", err)
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM working_memory WHERE id = ?`, p.ID); err != nil {
				return fmt.Errorf("scratchpad: archive delete: %w", err)
			}
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return len(pads), nil
}

// LoadArchivedScratchpads is the FORENSIC access path, and the only one. It requires a session id
// so an archived pad cannot be swept up by a broad query; naming the run is the whole point of the
// isolation contract. An empty taskID returns every archived pad for the session.
func (mm *Manager) LoadArchivedScratchpads(ctx context.Context, sessionID, taskID string) ([]ArchivedScratchpad, error) {
	if mm.store == nil || strings.TrimSpace(sessionID) == "" {
		return nil, nil
	}
	query := `SELECT id, session_id, COALESCE(task_id, ''), content, COALESCE(tags, ''), state,
	                 COALESCE(reason, ''), created_at, archived_at, COALESCE(distillation_json, '')
	            FROM scratchpad_archive
	           WHERE session_id = ?`
	args := []any{sessionID}
	if strings.TrimSpace(taskID) != "" {
		query += ` AND task_id = ?`
		args = append(args, taskID)
	}
	query += ` ORDER BY archived_at ASC, rowid ASC`

	rows, err := mm.store.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ArchivedScratchpad
	for rows.Next() {
		var a ArchivedScratchpad
		var rawTags, createdAt, archivedAt string
		if err := rows.Scan(&a.ID, &a.SessionID, &a.TaskID, &a.Content, &rawTags, &a.State,
			&a.Reason, &createdAt, &archivedAt, &a.Distillation); err != nil {
			return nil, err
		}
		a.Tags = unmarshalTags(rawTags)
		a.CreatedAt = parseSQLiteTime(createdAt)
		a.ArchivedAt = parseSQLiteTime(archivedAt)
		out = append(out, a)
	}
	return out, rows.Err()
}

// MarkScratchpadDistilled records that a pad's durable wisdom has been extracted and routed, and
// where it went. The body is left in place: marking and reclaiming are separate steps so a
// distillation can be audited against the source it came from before the source is gone.
func (mm *Manager) MarkScratchpadDistilled(ctx context.Context, id string, routed any) error {
	if mm.store == nil || id == "" {
		return nil
	}
	record, err := json.Marshal(routed)
	if err != nil {
		return fmt.Errorf("scratchpad: encode distillation record: %w", err)
	}
	_, err = mm.store.ExecContext(ctx,
		`UPDATE scratchpad_archive
		    SET state = ?, distilled_at = datetime('now'), distillation_json = ?
		  WHERE id = ?`,
		ScratchpadDistilled, string(record), id,
	)
	return err
}

const sqliteTimeLayout = "2006-01-02 15:04:05"

func parseSQLiteTime(s string) time.Time {
	t, err := time.Parse(sqliteTimeLayout, strings.TrimSpace(s))
	if err != nil {
		return time.Time{}
	}
	return t
}

// marshalTags stores tags as a sorted JSON array. Sorted because the tag set is a SET: two pads
// marked with the same tags in a different order must be indistinguishable, both to a reader and to
// anything that compares stored rows.
func marshalTags(tags []string) string {
	cleaned := normalizeTags(tags)
	if len(cleaned) == 0 {
		return ""
	}
	b, err := json.Marshal(cleaned)
	if err != nil {
		return ""
	}
	return string(b)
}

func unmarshalTags(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var tags []string
	if err := json.Unmarshal([]byte(raw), &tags); err != nil {
		return nil
	}
	return tags
}

// normalizeTags lowercases, trims, de-duplicates, and sorts. Tags are a marking primitive shared
// between whoever writes a pad and whoever queries for it later; "Plan" and "plan" being different
// marks would make the filter quietly lossy.
func normalizeTags(tags []string) []string {
	seen := make(map[string]bool, len(tags))
	out := make([]string, 0, len(tags))
	for _, t := range tags {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// hasAllTags reports whether have carries every tag in want (AND semantics). An empty want matches
// everything, so an unfiltered read returns the whole surface.
func hasAllTags(have, want []string) bool {
	wanted := normalizeTags(want)
	if len(wanted) == 0 {
		return true
	}
	present := make(map[string]bool, len(have))
	for _, t := range normalizeTags(have) {
		present[t] = true
	}
	for _, w := range wanted {
		if !present[w] {
			return false
		}
	}
	return true
}

// CurrentScratchpadTaskID resolves the task a new pad entry belongs to.
//
// It deliberately reuses the EXECUTIVE layer's notion of the current task rather than inventing a
// second one. The executive layer already decides what task a session is working on (that is what
// its plan, assumptions, and stopping criteria hang off), and a scratchpad is that task's scratch
// surface. Two independent definitions of "the current task" would drift, and a pad hanging off the
// wrong one would either be invisible to the work it belongs to or outlive it.
//
// The pipeline's per-turn task id is NOT usable here: it is minted fresh every turn, so a pad keyed
// on it would die at the end of the turn that wrote it, which is the opposite of a multi-stage
// working surface.
//
// Order: the session's current executive task, else the task its live pads already belong to, else
// a new id. The new id is durable from the moment the first entry is written, because the next call
// finds it through the live-pad lookup.
func (mm *Manager) CurrentScratchpadTaskID(ctx context.Context, sessionID string) (string, error) {
	if mm.store == nil || strings.TrimSpace(sessionID) == "" {
		return "", nil
	}
	if taskID, err := mm.latestTaskID(ctx, sessionID); err == nil && taskID != "" {
		return taskID, nil
	}
	var existing string
	err := mm.store.QueryRowContext(ctx,
		`SELECT COALESCE(task_id, '') FROM working_memory
		  WHERE session_id = ? AND entry_type = ? AND task_id IS NOT NULL
		  ORDER BY created_at DESC, rowid DESC LIMIT 1`,
		sessionID, EntryScratchpad,
	).Scan(&existing)
	if err == nil && existing != "" {
		return existing, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	return db.NewID(), nil
}

// ArchiveExpiredScratchpads archives every live pad belonging to a session that has gone archived
// or expired, and returns how many pads were moved.
//
// This is where a scratchpad's DEATH actually happens: a pad is created against a task, and when
// that task's context ends, it is reclaimed. Session expiry is that signal.
//
// It must run BEFORE consolidation's inactive-working-memory sweep, which deletes working_memory
// rows for archived and expired sessions outright. Running after it would mean pads are DESTROYED
// on expiry rather than archived -- burning exactly the forensic record that a failed multi-stage
// run would be root-caused from, and turning archive-not-delete into a promise the code breaks.
func (mm *Manager) ArchiveExpiredScratchpads(ctx context.Context) (int, error) {
	if mm.store == nil {
		return 0, nil
	}
	rows, err := mm.store.QueryContext(ctx,
		`SELECT DISTINCT w.session_id, COALESCE(w.task_id, '')
		   FROM working_memory w
		   JOIN sessions s ON s.id = w.session_id
		  WHERE w.entry_type = ? AND w.task_id IS NOT NULL
		    AND s.status IN ('archived', 'expired')`,
		EntryScratchpad,
	)
	if err != nil {
		return 0, err
	}
	type scope struct{ sessionID, taskID string }
	var scopes []scope
	for rows.Next() {
		var sc scope
		if err := rows.Scan(&sc.sessionID, &sc.taskID); err != nil {
			_ = rows.Close()
			return 0, err
		}
		scopes = append(scopes, sc)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	// Close before archiving: each archive opens a write transaction, and holding a read cursor
	// across it needlessly extends the lock-hold on an always-contended database.
	_ = rows.Close()

	var moved int
	for _, sc := range scopes {
		n, err := mm.ArchiveScratchpad(ctx, sc.sessionID, sc.taskID, "session expired")
		if err != nil {
			return moved, err
		}
		moved += n
	}
	return moved, nil
}

// CountScratchpadWithTag counts live pads on a task carrying a specific mark. It exists so a caller
// can ask "is this already here?" without loading pad CONTENT: the parked-overflow path asks that
// question on every oversized tool result, and answering it by reading every pad would mean loading
// the very payloads the budget exists to keep out of memory.
func (mm *Manager) CountScratchpadWithTag(ctx context.Context, sessionID, taskID, tag string) (int, error) {
	if mm.store == nil || sessionID == "" || taskID == "" || strings.TrimSpace(tag) == "" {
		return 0, nil
	}
	var n int
	// The mark is matched as a quoted JSON array member, so "sha:ab" cannot match "sha:abc".
	err := mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory
		  WHERE session_id = ? AND task_id = ? AND entry_type = ? AND tags LIKE ?`,
		sessionID, taskID, EntryScratchpad, "%"+`"`+strings.ToLower(strings.TrimSpace(tag))+`"`+"%",
	).Scan(&n)
	return n, err
}

// CountScratchpadEntries counts all live pads on a task. Used to bound how much one task may park.
func (mm *Manager) CountScratchpadEntries(ctx context.Context, sessionID, taskID string) (int, error) {
	if mm.store == nil || sessionID == "" || taskID == "" {
		return 0, nil
	}
	var n int
	err := mm.store.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM working_memory WHERE session_id = ? AND task_id = ? AND entry_type = ?`,
		sessionID, taskID, EntryScratchpad).Scan(&n)
	return n, err
}

// ErrScratchpadTaskFull is returned when a task already holds its maximum parked entries. It is a
// typed error so the caller can render an honest "the remainder could not be stored" notice rather
// than string-matching a message.
var ErrScratchpadTaskFull = errors.New("scratchpad: task is at its entry cap")

// ParkScratchpad performs the dedup check, the cap check, and the write as ONE transaction, and
// reports whether an identical entry was already present.
//
// WHY IT IS ONE CALL (KOP-118 (#352)): the parking path used to run those three as independent statements, so
// two concurrent parks for the same session and task could both pass the dedup check and both pass
// the cap check before either wrote. The pipeline's per-session serialization lock mitigates the
// common path, but it returns an EMPTY key (no lock at all) for session-resolution modes other than
// SessionFromChannel and SessionFromBody, so the mitigation is configuration-dependent and the race
// is real where it does not apply.
//
// The blast radius was bounded -- a duplicate row, not unbounded growth, since the cap still applies
// on the next call -- which is why it was rated LOW. It is fixed rather than documented because the
// fix is a transaction the store already provides, and an unremarked check-then-act reads as an
// oversight to the next reader.
//
// dedupTag "" disables the dedup check; maxEntries <= 0 disables the cap.
func (mm *Manager) ParkScratchpad(ctx context.Context, sessionID, taskID, content string, tags []string, dedupTag string, maxEntries int) (alreadyParked bool, err error) {
	if mm.store == nil {
		return false, nil
	}
	if strings.TrimSpace(sessionID) == "" || strings.TrimSpace(taskID) == "" {
		return false, fmt.Errorf("scratchpad: session_id and task_id are required (a pad with no task has no death)")
	}
	if strings.TrimSpace(content) == "" {
		return false, fmt.Errorf("scratchpad: refusing to record empty content")
	}
	// Same sink-level scrub WriteScratchpad applies. Parked overflow is durable, model-readable, and
	// retained for the archive window, so it is exactly the content that must not carry a credential.
	if safe, found := redact.Credentials(content); len(found) > 0 {
		log.Warn().Str("task_id", taskID).Strs("kinds", found).
			Msg("scratchpad: credentials scrubbed from parked content before durable write")
		content = safe
	}

	err = mm.store.InTx(ctx, func(tx *sql.Tx) error {
		if strings.TrimSpace(dedupTag) != "" {
			var n int
			if e := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM working_memory
				  WHERE session_id = ? AND task_id = ? AND entry_type = ? AND tags LIKE ?`,
				sessionID, taskID, EntryScratchpad,
				"%"+`"`+strings.ToLower(strings.TrimSpace(dedupTag))+`"`+"%").Scan(&n); e != nil {
				return e
			}
			if n > 0 {
				alreadyParked = true
				return nil
			}
		}
		if maxEntries > 0 {
			var n int
			if e := tx.QueryRowContext(ctx,
				`SELECT COUNT(*) FROM working_memory WHERE session_id = ? AND task_id = ? AND entry_type = ?`,
				sessionID, taskID, EntryScratchpad).Scan(&n); e != nil {
				return e
			}
			if n >= maxEntries {
				return fmt.Errorf("%w: %d entries (cap %d)", ErrScratchpadTaskFull, n, maxEntries)
			}
		}
		_, e := tx.ExecContext(ctx,
			`INSERT INTO working_memory (id, session_id, task_id, entry_type, content, importance, tags)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			db.NewID(), sessionID, taskID, EntryScratchpad, content, scratchpadImportance, marshalTags(tags))
		return e
	})
	return alreadyParked, err
}
