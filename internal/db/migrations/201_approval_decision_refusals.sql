-- Refused approval decisions (KOP-310).
--
-- WHY A TABLE AND NOT A LOG LINE. A replayed or spoofed approval is a security event, and a log
-- line rotates away. This is the audit trail of every decision the engine REFUSED: a press on a
-- request that is no longer waiting, a press or answer from someone who is not an operator, an
-- operator outside approvals.approvers, and an answer that arrived by email.
--
-- It is evidence only. The decision of record is approval_requests.status, so pruning this table
-- never changes what may run.
--
-- approval_id is NULL when the press named no waiting request. press_token is then the only name
-- the press carried (channel.ApprovalPressToken), kept so a replay can be traced to its request.
--
-- This mirrors schemaDDLApprovalRefusals in internal/db/schema_ddl_approval_refusals.go. A fresh
-- database gets the table from the baseline DDL; this file carries it to existing installs.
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
