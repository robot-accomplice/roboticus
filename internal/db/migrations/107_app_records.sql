-- Durable app records (KOP-289). An app keeps decisions, risks and actions here, SEPARATE from memory.
--
-- WHY A TABLE OF ITS OWN. Memory decays: it is demoted, consolidated and pruned by design. A
-- decision, a risk or an action the user is on the hook for must not fade because nobody recalled
-- it this month. Putting records in a memory table would hand them to the decay lifecycle; a table
-- the lifecycle does not know about cannot be pruned by it. The table is classed
-- retentionStaticExempt, so no age rule reaches it.
--
-- The primary key is (app_id, kind, record_id): a record id is unique within an app and kind, and
-- two apps may reuse the same id without colliding.
--
-- body is JSON, enforced here rather than trusted to every writer. author is the identity that
-- last wrote the row (create or update), kept for accountability.
--
-- REDACTION IN PLACE (EA-R85). A retention duty can require erasing the CONTENT of a record while
-- the fact that it existed stays: the row, its id, kind and status survive, so references to it do
-- not dangle. redacted_at and redacted_by answer "was this record redacted, when, by whom" without
-- the original text. NULL redacted_at means the body has never been redacted.
CREATE TABLE IF NOT EXISTS app_records (
    app_id      TEXT NOT NULL,
    kind        TEXT NOT NULL,
    record_id   TEXT NOT NULL,
    body        TEXT NOT NULL CHECK(json_valid(body)),
    status      TEXT NOT NULL,
    author      TEXT NOT NULL,
    created_at  TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at  TEXT NOT NULL DEFAULT (datetime('now')),
    redacted_at TEXT,
    redacted_by TEXT,
    PRIMARY KEY (app_id, kind, record_id)
);
CREATE INDEX IF NOT EXISTS idx_app_records_kind   ON app_records(app_id, kind, created_at);
CREATE INDEX IF NOT EXISTS idx_app_records_status ON app_records(app_id, status, created_at);
