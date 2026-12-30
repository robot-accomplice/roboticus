-- Phase 1 Proactive Initiative Architecture: live Commitment Ledger + RCA event log.
CREATE TABLE IF NOT EXISTS commitments (
    id                TEXT PRIMARY KEY,
    title             TEXT NOT NULL,
    kind              TEXT NOT NULL DEFAULT 'user_goal',
    status            TEXT NOT NULL DEFAULT 'active',
    owner             TEXT NOT NULL DEFAULT 'operator',
    due_at            DATETIME,
    priority          REAL NOT NULL DEFAULT 0.5,
    verification_hint TEXT NOT NULL DEFAULT '',
    source_ref        TEXT NOT NULL DEFAULT '',
    last_checked_at   DATETIME,
    created_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at        DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_commitments_status_due
    ON commitments(status, due_at, priority DESC);

CREATE TABLE IF NOT EXISTS agency_initiative_events (
    id                 TEXT PRIMARY KEY,
    trigger_source     TEXT NOT NULL,
    commitment_id      TEXT NOT NULL DEFAULT '',
    action_class       TEXT NOT NULL DEFAULT '',
    brief_json         TEXT NOT NULL DEFAULT '{}',
    value_score        REAL NOT NULL DEFAULT 0,
    urgency_score      REAL NOT NULL DEFAULT 0,
    interruption_cost  REAL NOT NULL DEFAULT 0,
    net_score          REAL NOT NULL DEFAULT 0,
    channel            TEXT NOT NULL DEFAULT '',
    outcome            TEXT NOT NULL DEFAULT '',
    suppression_reason TEXT NOT NULL DEFAULT '',
    created_at         DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
);

CREATE INDEX IF NOT EXISTS idx_agency_initiative_events_created
    ON agency_initiative_events(created_at DESC);
