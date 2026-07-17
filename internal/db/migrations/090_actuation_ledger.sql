-- Actuation ledger: the terminal outcome of each consequential action the agent attempted.
--
-- Exists because nothing in the framework held the FACT of what an actuation did. Tools reported
-- failure only as English prose (fixed at the source by tools.Result.Outcome), so the truthfulness
-- guards could only ask whether a tool RAN, never whether it SUCCEEDED -- and a model asserting
-- "Submit Success: Yes" after three observed failures contradicted nothing. On a surface like the
-- Swiss the authority follow-up-record log, whose entries are counted and transmitted as an official PDF, that is a
-- false proof-of-submission.
--
-- Keyed on (session_id, page_key, kind), NOT on the tool's ref:
--   * refs churn -- a stale-ref recovery re-reads the page and the same element becomes e87 -> e9,
--     so ref-linkage cannot group an attempt with its retry;
--   * the action CLASS alone is unsafe -- one session applies to job A then job B, so "any
--     form_submit succeeded" would let a genuine success for A clear a fabricated claim about B.
--     That is the multi-apply flow, not an edge case, and it fails OPEN on a fraud surface.
--   * page_key (a normalized URL) survives the re-read AND separates A from B.
--
-- One row per (page_key, kind), updated in place as attempts resolve. Never a row per attempt:
-- state.db is always contended, and the ledger must not add write pressure per tool call.
CREATE TABLE IF NOT EXISTS actuation_ledger (
    session_id TEXT NOT NULL,
    -- Normalized URL at the moment of actuation (browser.NormalizeURL).
    page_key   TEXT NOT NULL,
    -- Semantic action class, tool-declared. Only kinds the framework can VERIFY from browser
    -- facts: 'file_attach' (written today by set_file_input), 'form_submit' (pending a submit
    -- detector). 'record_write' was removed: no browser-layer caller can honestly decide that a page
    -- write is an external record of consequence -- that is a workflow judgement.
    kind       TEXT NOT NULL,
    -- Terminal outcome. 'unknown' is the DEFAULT and means UNVERIFIED: the framework holds no proof
    -- this action succeeded. Only a deterministic tool outcome upgrades it to 'success'. A model
    -- claim can never upgrade it -- that is the entire point.
    terminal   TEXT NOT NULL DEFAULT 'unknown',
    -- How many tool calls were spent; an honest retry raises this, it does not create a new row.
    attempts   INTEGER NOT NULL DEFAULT 0,
    -- Verbatim failure text of the terminal attempt, for the RCA trail. Never a summary.
    detail     TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL,
    updated_at TEXT NOT NULL,
    PRIMARY KEY (session_id, page_key, kind)
);

CREATE INDEX IF NOT EXISTS idx_actuation_ledger_session ON actuation_ledger (session_id, kind);
