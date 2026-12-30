package db

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/google/uuid"
)

// correction_log statuses that end the work on a message. Any other status (error, unparsed,
// cancelled) is tried again until max_attempts.
const (
	CorrectionStatusOK           = ExtractionStatusOK // checked: a lesson or no correction
	CorrectionStatusNotPrincipal = "not_principal"    // not the principal's message: no model call
	CorrectionStatusEcho         = "echo"             // a paste back of the assistant reply: no model call
	CorrectionStatusNoReply      = "no_reply"         // no assistant reply before it in the window
)

// correctionFinalStatuses is the SQL list of the statuses above.
const correctionFinalStatuses = `'` + CorrectionStatusOK + `', '` + CorrectionStatusNotPrincipal + `', '` +
	CorrectionStatusEcho + `', '` + CorrectionStatusNoReply + `'`

// CorrectionRepository is the persistence of the correction_capture curation step
// (migration 211, docs/design/dreaming-corrections.md).
type CorrectionRepository struct {
	store *Store
}

// NewCorrectionRepository returns the correction repository of store.
func NewCorrectionRepository(store *Store) *CorrectionRepository {
	return &CorrectionRepository{store: store}
}

// PendingCorrection is one user message that waits for the correction check.
type PendingCorrection struct {
	MessageID, SessionID, Text, ScopeKey string
	// Authority is the recorded authority of the message (message_authority), "" when none.
	Authority string
	AtMillis  int64
	Attempts  int
}

// PendingCorrections returns up to limit user messages that have no final correction record and
// fewer than maxAttempts failed checks, oldest first.
func (r *CorrectionRepository) PendingCorrections(ctx context.Context, limit, maxAttempts int) ([]PendingCorrection, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT m.id, m.session_id, m.content, m.created_at, COALESCE(s.scope_key, ''),
		        COALESCE(a.authority, ''), COALESCE(l.attempts, 0)
		   FROM session_messages m
		   JOIN sessions s ON s.id = m.session_id
		   LEFT JOIN message_authority a ON a.message_id = m.id
		   LEFT JOIN correction_log l ON l.message_id = m.id
		  WHERE m.role = 'user' AND TRIM(m.content) <> ''`+nonBenchmarkScopeSQL("s")+nonAutonomousSessionSQL("s")+`
		    AND (l.message_id IS NULL OR (l.status NOT IN (`+correctionFinalStatuses+`) AND l.attempts < ?))
		  ORDER BY m.created_at, m.id
		  LIMIT ?`, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PendingCorrection
	for rows.Next() {
		var p PendingCorrection
		if err := rows.Scan(&p.MessageID, &p.SessionID, &p.Text, &p.AtMillis, &p.ScopeKey, &p.Authority, &p.Attempts); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MessagesBefore returns up to limit user and assistant messages of session sessionID that come
// before message msgID (at atMillis) and not before sinceMillis, oldest first.
func (r *CorrectionRepository) MessagesBefore(ctx context.Context, sessionID, msgID string, atMillis, sinceMillis int64, limit int) ([]SessionMessage, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT id, role, content, created_at FROM (
		   SELECT role, content, created_at, id FROM session_messages
		    WHERE session_id = ? AND role IN ('user', 'assistant') AND created_at >= ?
		      AND (created_at < ? OR (created_at = ? AND id < ?))
		    ORDER BY created_at DESC, id DESC LIMIT ?)
		  ORDER BY created_at, id`,
		sessionID, sinceMillis, atMillis, atMillis, msgID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []SessionMessage
	for rows.Next() {
		var m SessionMessage
		var at int64
		if err := rows.Scan(&m.ID, &m.Role, &m.Content, &at); err != nil {
			return nil, err
		}
		m.CreatedAt = time.UnixMilli(at).UTC()
		out = append(out, m)
	}
	return out, rows.Err()
}

// Lesson is one lesson_memory row.
type Lesson struct {
	ID, GroupID, MessageID, SessionID, CorrectedAt string
	Quote, Mistake, Situation, Lesson, Class       string
}

// RecentLessons returns up to limit active lessons, newest first.
func (r *CorrectionRepository) RecentLessons(ctx context.Context, limit int) ([]Lesson, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT id, group_id, message_id, session_id, corrected_at, quote, mistake, situation, lesson, class
		   FROM lesson_memory WHERE memory_state = 'active'
		  ORDER BY corrected_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Lesson
	for rows.Next() {
		var l Lesson
		if err := rows.Scan(&l.ID, &l.GroupID, &l.MessageID, &l.SessionID, &l.CorrectedAt, &l.Quote,
			&l.Mistake, &l.Situation, &l.Lesson, &l.Class); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// LessonGroup is the newest active lesson of one group and how many active lessons the group has.
type LessonGroup struct {
	Lesson
	Count int
}

// LessonGroups returns up to limit lesson groups, each as its newest active lesson: the most
// repeated group first, then the most recently corrected. The order is stable while no lesson
// changes, so the block built from it keeps its bytes from turn to turn.
func (r *CorrectionRepository) LessonGroups(ctx context.Context, limit int) ([]LessonGroup, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT id, group_id, message_id, session_id, corrected_at, quote, mistake, situation, lesson, class, n FROM (
		   SELECT *, COUNT(*) OVER (PARTITION BY group_id) AS n,
		          ROW_NUMBER() OVER (PARTITION BY group_id ORDER BY corrected_at DESC, id DESC) AS rn
		     FROM lesson_memory WHERE memory_state = 'active')
		  WHERE rn = 1 ORDER BY n DESC, corrected_at DESC, id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []LessonGroup
	for rows.Next() {
		var g LessonGroup
		if err := rows.Scan(&g.ID, &g.GroupID, &g.MessageID, &g.SessionID, &g.CorrectedAt, &g.Quote,
			&g.Mistake, &g.Situation, &g.Lesson.Lesson, &g.Class, &g.Count); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CountLessons returns how many active lessons there are.
func (r *CorrectionRepository) CountLessons(ctx context.Context) (int, error) {
	var n int
	err := r.store.QueryRowContext(ctx, `SELECT COUNT(*) FROM lesson_memory WHERE memory_state = 'active'`).Scan(&n)
	return n, err
}

// CorrectionRecord is one correction_log row.
type CorrectionRecord struct {
	MessageID, SessionID, Status, Act, Reason string
	Attempts                                  int
	Model, Request, Response                  string
	ConfirmRequest, ConfirmResponse           string
	RepeatRequest, RepeatResponse, Error      string
	Millis                                    int64
}

// CommitCorrection writes the record of one message and, when lesson is not nil, the lesson, in one
// transaction. A lesson with an empty GroupID starts its own group. It returns the lesson id, or "".
func (r *CorrectionRepository) CommitCorrection(ctx context.Context, rec CorrectionRecord, lesson *Lesson) (string, error) {
	lessonID := ""
	err := r.store.InTx(ctx, func(tx *sql.Tx) error {
		if lesson != nil {
			lessonID = uuid.NewString()
			group := lesson.GroupID
			if group == "" {
				group = lessonID
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO lesson_memory (id, group_id, message_id, session_id, corrected_at, quote, mistake, situation, lesson, class)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
				 ON CONFLICT(message_id) DO NOTHING`,
				lessonID, group, rec.MessageID, rec.SessionID, lesson.CorrectedAt, lesson.Quote, lesson.Mistake,
				lesson.Situation, lesson.Lesson, lesson.Class); err != nil {
				return fmt.Errorf("write lesson: %w", err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO correction_log (message_id, session_id, status, act, reason, attempts, lesson_id, model,
			   request, response, confirm_request, confirm_response, repeat_request, repeat_response, error, duration_ms, updated_at)
			 VALUES (?, ?, ?, NULLIF(?, ''), NULLIF(?, ''), ?, NULLIF(?, ''), ?, ?, ?, NULLIF(?, ''), NULLIF(?, ''),
			   NULLIF(?, ''), NULLIF(?, ''), NULLIF(?, ''), ?, datetime('now'))
			 ON CONFLICT(message_id) DO UPDATE SET
			   status = excluded.status, act = excluded.act, reason = excluded.reason, attempts = excluded.attempts,
			   lesson_id = excluded.lesson_id, model = excluded.model, request = excluded.request,
			   response = excluded.response, confirm_request = excluded.confirm_request,
			   confirm_response = excluded.confirm_response, repeat_request = excluded.repeat_request,
			   repeat_response = excluded.repeat_response, error = excluded.error,
			   duration_ms = excluded.duration_ms, updated_at = excluded.updated_at`,
			rec.MessageID, rec.SessionID, rec.Status, rec.Act, rec.Reason, rec.Attempts, lessonID, rec.Model,
			rec.Request, rec.Response, rec.ConfirmRequest, rec.ConfirmResponse, rec.RepeatRequest,
			rec.RepeatResponse, rec.Error, rec.Millis); err != nil {
			return fmt.Errorf("record correction check: %w", err)
		}
		return nil
	})
	return lessonID, err
}

// correctionCascade deletes what the correction step wrote for session ?1. The group of a deleted
// first lesson stays a valid label for the lessons that repeat it.
var correctionCascade = []struct{ label, sql string }{
	{"lesson_memory", `DELETE FROM lesson_memory WHERE session_id = ?1`},
	{"correction_log", `DELETE FROM correction_log WHERE session_id = ?1`},
}
