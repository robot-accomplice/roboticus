-- Operator grants for a skill cli_allowlist (KOP-346).
--
-- WHY TWO TABLES. They are two facts with two different lifetimes. skill_cli_grants is the grant
-- of record: what an operator allows RIGHT NOW, one row per skill+binary, and the only thing read
-- when a binary is authorized. It is bounded by skill count, so no clock prunes it: an expiring
-- grant would disarm a working skill with no operator deciding anything.
-- skill_cli_grant_events is the trail: who decided what, when and why, refusals included. It only
-- grows, so the operator owns its window like any other audit record. The trail never answers
-- "what is allowed", so the split adds no second authority over the live fact.
--
-- The rationale in full lives on SkillCLIGrantRepository in internal/db/skill_cli_grant_repo.go.
--
-- This mirrors schemaDDLSkillCLIGrants in internal/db/schema_ddl_skill_cli_grants.go. A fresh
-- database gets the tables from the baseline DDL; this file carries them to existing installs.
CREATE TABLE IF NOT EXISTS skill_cli_grants (
    skill TEXT NOT NULL,
    binary TEXT NOT NULL,
    actor TEXT,
    reason TEXT,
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
