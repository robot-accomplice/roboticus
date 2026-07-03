-- Per-role tool policy: restrict which tools the agent may call on behalf of a bound
-- user of a given RBAC role. Layered ON TOP of authority-level gating (purely
-- restrictive: a role policy can only forbid tools, never grant one the role's authority
-- would deny). An absent row means no per-role restriction for that role.
CREATE TABLE IF NOT EXISTS rbac_role_tool_policies (
    role TEXT PRIMARY KEY,           -- operator | peer | external | (future roles)
    mode TEXT NOT NULL,              -- 'deny' (forbid listed tools) | 'allow' (permit ONLY listed)
    tools_json TEXT NOT NULL,        -- JSON array of tool names
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
