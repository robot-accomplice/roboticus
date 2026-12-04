// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLApprovalRefusals is the baseline DDL for the trail of refused approval decisions
// (KOP-310). The rationale lives in migrations/201_approval_decision_refusals.sql.
const schemaDDLApprovalRefusals = `
CREATE TABLE IF NOT EXISTS approval_decision_refusals (
    id TEXT PRIMARY KEY,
    approval_id TEXT,
    press_token TEXT,
    attempted TEXT NOT NULL,
    channel TEXT,
    actor TEXT,
    reason TEXT NOT NULL,
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);
CREATE INDEX IF NOT EXISTS idx_approval_decision_refusals_approval ON approval_decision_refusals(approval_id);
`
