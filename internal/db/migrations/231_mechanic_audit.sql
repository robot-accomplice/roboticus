-- Audit trail for every autonomous or operator-confirmed mechanic repair action (KOP-75, Rule 13).
-- Records both applied and failed actions with their domain, risk tier, summary, reversal, and error
-- so autonomous self-healing is reconstructible after the fact.
CREATE TABLE IF NOT EXISTS mechanic_audit (
    id         TEXT PRIMARY KEY,
    domain     TEXT NOT NULL,
    tier       TEXT NOT NULL,
    action_key TEXT NOT NULL DEFAULT '',
    outcome    TEXT NOT NULL,
    summary    TEXT NOT NULL,
    reversal   TEXT NOT NULL DEFAULT '',
    error_msg  TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE INDEX IF NOT EXISTS idx_mechanic_audit_created ON mechanic_audit(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_mechanic_audit_domain ON mechanic_audit(domain, created_at DESC);
