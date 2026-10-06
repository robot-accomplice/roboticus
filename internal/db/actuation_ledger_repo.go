package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ActuationKind is the semantic class of a consequential action.
//
// Tool-declared, never inferred. A tool that cannot know its own class (a generic browser_click
// cannot tell a submit from a navigation) declares nothing and gets no ledger row -- which reads as
// UNVERIFIED, the honest answer. The guard's job is not to prove an action succeeded; it is to
// refuse a success claim the framework never verified, so an absent row is a safe answer rather
// than a gap.
type ActuationKind string

const (
	// ActuationFileAttach: a file was handed to a page input. set_file_input knows what it is.
	ActuationFileAttach ActuationKind = "file_attach"
	// ActuationFormSubmit: a form submission was actuated. NOT YET WRITTEN by any caller -- a click is
	// just a click, and knowing one submitted a form needs a DOM check (the target is type=submit, or a
	// submit event fired) that does not exist yet. Kept because it is DETECTABLE from browser facts and
	// is the next writer; if that detector is not built, this constant goes the way of record_write.
	ActuationFormSubmit ActuationKind = "form_submit"
	// ActuationCredentialFill: an operator credential was typed into a page. The framework
	// knows this as a browser fact -- it resolved the reference itself -- so it satisfies the
	// rule above that a kind must be detectable rather than inferred from a workflow.
	//
	// It exists because this was the only actuation in the product with no recorded state:
	// the highest-value one, in a codebase that added post_click_url specifically so an
	// autonomous actuation could be root-caused after the fact. The row records the
	// DESTINATION page and never the value; a screenshot receipt is deliberately NOT taken
	// here, because a receipt of a login form is a picture of the secret being entered.
	ActuationCredentialFill ActuationKind = "credential_fill"
)

// record_write ("an entry was written to an external record of consequence") was REMOVED, not merely
// left unused. Nothing at the browser layer can detect it: whether a page write constitutes an
// external record of consequence is a WORKFLOW judgement, not a browser fact. A kind no caller can
// ever honestly write is a gated empty seam inside a table -- it invites a future maintainer to assume
// the framework tracks external record-writes, which it does not and, from here, cannot. It was also
// the one kind shaped by a single workflow (an functional-gate filing) rather than by the browser.

// ActuationTerminal is the ledger's verdict for one (page, kind).
type ActuationTerminal string

const (
	// ActuationUnverified is the DEFAULT and the safe answer: the framework holds no proof this
	// action succeeded. Absence of evidence is recorded as absence, never as success. Only a
	// deterministic tool outcome upgrades it; a model claim never can.
	ActuationUnverified ActuationTerminal = "unknown"
	ActuationSuccess    ActuationTerminal = "success"
	ActuationFailed     ActuationTerminal = "failed"
	ActuationPartial    ActuationTerminal = "partial"
)

// ErrNoActuation reports that the ledger holds no entry for a (page, kind).
var ErrNoActuation = errors.New("db: no actuation recorded")

// RecordActuation upserts the terminal outcome for one (session, page, kind).
//
// One row per (page_key, kind), updated in place -- never a row per attempt. state.db is always
// contended and the ledger must not add a write per tool call. attempts increments so an honest
// retry is visible without fragmenting the record.
//
// page_key must come from browser.NormalizeURL: refs churn (a stale-ref re-read turns e87 into e9,
// so ref-linkage cannot group an attempt with its retry) while the URL survives the re-read AND
// separates one job record from the next. Keying on the action class alone would let a genuine
// success for job A clear a fabricated claim about job B in the same session -- which is the
// multi-apply flow, and fails OPEN on a fraud surface.
func RecordActuation(ctx context.Context, store Querier, sessionID, pageKey string, kind ActuationKind, terminal ActuationTerminal, detail string) error {
	if store == nil {
		return ErrNilStore
	}
	sessionID, pageKey = strings.TrimSpace(sessionID), strings.TrimSpace(pageKey)
	if sessionID == "" || pageKey == "" || kind == "" {
		return errors.New("db: actuation needs a session, a page key and a kind")
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	_, err := store.ExecContext(ctx, `
		INSERT INTO actuation_ledger (session_id, page_key, kind, terminal, attempts, detail, created_at, updated_at)
		VALUES (?, ?, ?, ?, 1, ?, ?, ?)
		ON CONFLICT(session_id, page_key, kind) DO UPDATE SET
			terminal   = excluded.terminal,
			attempts   = actuation_ledger.attempts + 1,
			detail     = excluded.detail,
			updated_at = excluded.updated_at`,
		sessionID, pageKey, string(kind), string(terminal), detail, now, now)
	return err
}

// ActuationOutcome reports the recorded terminal outcome for one (session, page, kind).
//
// Returns ErrNoActuation when nothing was recorded. Callers MUST treat that as UNVERIFIED, never as
// success: the whole point is that silence is not a claim.
func ActuationOutcome(ctx context.Context, store Querier, sessionID, pageKey string, kind ActuationKind) (ActuationTerminal, string, error) {
	if store == nil {
		return ActuationUnverified, "", ErrNilStore
	}
	var terminal, detail string
	err := store.QueryRowContext(ctx, `
		SELECT terminal, detail FROM actuation_ledger
		WHERE session_id = ? AND page_key = ? AND kind = ?`,
		strings.TrimSpace(sessionID), strings.TrimSpace(pageKey), string(kind)).Scan(&terminal, &detail)
	if errors.Is(err, sql.ErrNoRows) {
		return ActuationUnverified, "", ErrNoActuation
	}
	if err != nil {
		return ActuationUnverified, "", err
	}
	return ActuationTerminal(terminal), detail, nil
}

// SessionActuations returns every recorded actuation for a session, newest first.
//
// Serves the consumer that must report what actually happened across many turns: a record written
// long after the action needs the outcome the framework observed, not the model's recollection of it.
func SessionActuations(ctx context.Context, store Querier, sessionID string) ([]ActuationRow, error) {
	if store == nil {
		return nil, ErrNilStore
	}
	rows, err := store.QueryContext(ctx, `
		SELECT page_key, kind, terminal, attempts, detail, updated_at
		FROM actuation_ledger WHERE session_id = ? ORDER BY updated_at DESC`,
		strings.TrimSpace(sessionID))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var out []ActuationRow
	for rows.Next() {
		var r ActuationRow
		var kind, terminal string
		if err := rows.Scan(&r.PageKey, &kind, &terminal, &r.Attempts, &r.Detail, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.Kind, r.Terminal = ActuationKind(kind), ActuationTerminal(terminal)
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActuationRow is one recorded consequential action.
type ActuationRow struct {
	PageKey   string
	Kind      ActuationKind
	Terminal  ActuationTerminal
	Attempts  int
	Detail    string
	UpdatedAt string
}
