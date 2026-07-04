CREATE TABLE IF NOT EXISTS rbac_users (
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TABLE IF NOT EXISTS rbac_identity_bindings (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES rbac_users(id) ON DELETE CASCADE,
    channel TEXT NOT NULL,
    sender_id TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE(channel, sender_id)
);
CREATE INDEX IF NOT EXISTS idx_rbac_identity_bindings_lookup ON rbac_identity_bindings(channel, sender_id);

CREATE TABLE IF NOT EXISTS rbac_role_assignments (
    id TEXT PRIMARY KEY,
    user_id TEXT NOT NULL REFERENCES rbac_users(id) ON DELETE CASCADE,
    role TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    UNIQUE(user_id)
);

CREATE TABLE IF NOT EXISTS rbac_audit_events (
    id TEXT PRIMARY KEY,
    action TEXT NOT NULL,
    user_id TEXT,
    field TEXT,
    old_value TEXT,
    new_value TEXT,
    actor TEXT,
    created_at TEXT NOT NULL DEFAULT (datetime('now'))
);
CREATE INDEX IF NOT EXISTS idx_rbac_audit_events_user ON rbac_audit_events(user_id, created_at DESC);
