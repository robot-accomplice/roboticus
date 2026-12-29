// Code organization: part of package db, split from schema_ddl.go (~500-line cap).
package db

// schemaDDLSeedPacks is the baseline DDL for seed pack loans and row provenance
// (Dreaming Plan Phase 2 item 5 / Scenario S3). Mirrors migrations/213_seed_packs.sql.
const schemaDDLSeedPacks = `
CREATE TABLE IF NOT EXISTS seed_pack_loans (
    id TEXT PRIMARY KEY,
    version TEXT NOT NULL,
    author TEXT NOT NULL,
    trust TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    status TEXT NOT NULL DEFAULT 'active',
    lent_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    withdrawn_at INTEGER,
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER))
);

CREATE TABLE IF NOT EXISTS seed_pack_entries (
    id TEXT PRIMARY KEY,
    pack_id TEXT NOT NULL,
    pack_version TEXT NOT NULL,
    entry_kind TEXT NOT NULL,
    entry_key TEXT NOT NULL,
    target_table TEXT NOT NULL,
    target_id TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'active',
    created_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    updated_at INTEGER NOT NULL DEFAULT (CAST(unixepoch('subsec') * 1000 AS INTEGER)),
    UNIQUE(pack_id, entry_kind, entry_key)
);
CREATE INDEX IF NOT EXISTS idx_seed_pack_entries_pack ON seed_pack_entries(pack_id, status);
CREATE INDEX IF NOT EXISTS idx_seed_pack_entries_target ON seed_pack_entries(target_table, target_id);
`
