// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLSkillCLIGrants is the baseline DDL for the operator grant surface of a skill
// cli_allowlist (KOP-346). The rationale for the two-table split lives on
// SkillCLIGrantRepository in skill_cli_grant_repo.go.
const schemaDDLSkillCLIGrants = `
-- The grant of record: what an operator allows RIGHT NOW, one row per skill+binary. It is
-- separate from the trail below because the two facts have different lifetimes. A standing
-- grant must not expire on a clock (a pruned row would silently disarm a working skill), while
-- the trail of who decided what and when is an audit record the operator owns the window on.
CREATE TABLE IF NOT EXISTS skill_cli_grants (
    skill TEXT NOT NULL,
    binary TEXT NOT NULL,
    actor TEXT,
    reason TEXT,
    content_hash TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (skill, binary)
);

CREATE TABLE IF NOT EXISTS skill_cli_grant_events (
    id TEXT PRIMARY KEY,
    skill TEXT NOT NULL,
    binaries_json TEXT NOT NULL DEFAULT '[]',
    decision TEXT NOT NULL,
    actor TEXT,
    reason TEXT,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
-- SQLite appends the rowid to every index entry, so this index is already skill-then-write-order,
-- which is the order the grant fold needs. Naming rowid here is rejected by SQLite.
CREATE INDEX IF NOT EXISTS idx_skill_cli_grant_events_skill ON skill_cli_grant_events(skill);
`
