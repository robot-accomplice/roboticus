-- Calendar reference store (KOP-356). EA-R54 requires the ledger to link each action to its
-- Proposal id and its calendar write id. Without a stored reference a deferred or failed write
-- leaves no record, so the assistant cannot answer "which event did I create for that proposal",
-- and a retry cannot tell a first write from a second one.
--
-- WHY THIS IS NOT A ROW IN memory_scope. The ticket asked for the reference to be tagged in
-- memory_scope. It cannot be. That table's CHECK admits six values, its header binds that list to
-- db.MemoryScopeLayers under test, and the six are the six real memory tables. A calendar
-- reference is not a memory layer. Widening the CHECK would break an invariant the schema states
-- about itself to make room for a row that is not memory.
--
-- The privacy property is kept, not dropped. Migration 101 says the boundary "lives in retrieval,
-- not here": a FILTER constraint is a hard AND, and an unscoped row never satisfies a filter. Here
-- the two scope columns are NOT NULL and non-empty, so an unscoped row cannot exist at all, and
-- every read path must name a scope to match the primary key. A reference belongs to exactly one
-- principal, so it needs its own columns and not a many-to-many side table.
--
-- scope_kind and scope_id are free-form text, as in memory_scope. The engine attaches no meaning to
-- any kind. The executive assistant writes 'principal' and the principal id (E9).
--
-- The PRIMARY KEY is the identity of the event, not a lookup optimization: one provider event in
-- one calendar under one scope is one row. A second write of the same event updates it rather than
-- adding a duplicate reference that two later reads would disagree about.
--
-- starts_at and ends_at are SQLite datetime text in UTC ('2026-11-15 09:00:00'), the format every
-- other timestamp in this schema uses and the format the retention cutoff is built in.
--
-- RETENTION PRUNES ON ends_at AND NOT ON created_at (EA-R85, KOP-287). A reference is written when
-- the event is created, which may be long before the event happens. Cutting on created_at would
-- delete the reference for a meeting that has not taken place yet, which is the live record and not
-- an aged one. ends_at answers the question the policy asks: how long after the meeting is over do
-- we keep the pointer to it. A NULL ends_at is never matched by the cutoff, so a reference whose
-- time is unknown is retained rather than destroyed.
CREATE TABLE IF NOT EXISTS calendar_refs (
    scope_kind            TEXT NOT NULL CHECK (length(scope_kind) > 0),
    scope_id              TEXT NOT NULL CHECK (length(scope_id) > 0),
    calendar              TEXT NOT NULL CHECK (length(calendar) > 0),
    provider_event_id     TEXT NOT NULL CHECK (length(provider_event_id) > 0),
    starts_at             TEXT,
    ends_at               TEXT,
    title                 TEXT NOT NULL DEFAULT '',
    attendees             TEXT NOT NULL DEFAULT '[]',
    status                TEXT NOT NULL DEFAULT '',
    invitation_message_id TEXT NOT NULL DEFAULT '',
    created_at            TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (scope_kind, scope_id, calendar, provider_event_id)
);

-- The read path lists one principal's references in time order.
CREATE INDEX IF NOT EXISTS idx_calendar_refs_scope_time
    ON calendar_refs(scope_kind, scope_id, starts_at);
