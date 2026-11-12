-- Scope tags for memory rows, kept OUT of the six memory tables.
--
-- WHY A SIDE TABLE. A row can carry several scopes at once (an executive assistant's note is for
-- principal:a AND contact:c AND thread:t; a project manager's is for project:p AND issue:i AND
-- person:x), so a single scope column would not fit. Adding columns to six tables would also force
-- six backfills and six index sets. One table keyed (layer, row id, kind, id) serves every layer.
--
-- KIND AND ID ARE FREE-FORM TEXT. The engine attaches no meaning to any kind. The only rule the
-- engine enforces is the one retrieval applies: a FILTER constraint is a hard AND, and an
-- unscoped row never satisfies a filter. That rule is what makes a principal scope a privacy
-- boundary; it lives in retrieval, not here.
--
-- THE CHECK LIST MUST MATCH db.MemoryScopeLayers (a test compares them). It names the six real
-- memory tables. memory_row_id is TEXT because every memory table keys on `id TEXT PRIMARY KEY`.
--
-- LIFECYCLE. A scope row lives and dies with its memory row. One AFTER DELETE trigger per memory
-- table removes the tags in the same statement (model: the FTS _ad triggers). Ids can be reused,
-- so a surviving tag could attach to an UNRELATED later row and leak it across a privacy
-- boundary. The consolidation orphan sweep is the backstop for deletes that bypass triggers
-- (for example a restore from a file copy).

CREATE TABLE IF NOT EXISTS memory_scope (
    memory_layer  TEXT NOT NULL CHECK (memory_layer IN (
        'working_memory', 'episodic_memory', 'semantic_memory',
        'procedural_memory', 'relationship_memory', 'knowledge_facts')),
    memory_row_id TEXT NOT NULL,
    scope_kind    TEXT NOT NULL CHECK (length(scope_kind) > 0),
    scope_id      TEXT NOT NULL CHECK (length(scope_id) > 0),
    created_at    TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (memory_layer, memory_row_id, scope_kind, scope_id)
);

-- Serves the filter and boost lookups: "which rows of this layer carry scope kind:id".
CREATE INDEX IF NOT EXISTS idx_memory_scope_lookup ON memory_scope(scope_kind, scope_id, memory_layer);

CREATE TRIGGER IF NOT EXISTS working_memory_scope_ad AFTER DELETE ON working_memory BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'working_memory' AND memory_row_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS episodic_memory_scope_ad AFTER DELETE ON episodic_memory BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'episodic_memory' AND memory_row_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS semantic_memory_scope_ad AFTER DELETE ON semantic_memory BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'semantic_memory' AND memory_row_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS procedural_memory_scope_ad AFTER DELETE ON procedural_memory BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'procedural_memory' AND memory_row_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS relationship_memory_scope_ad AFTER DELETE ON relationship_memory BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'relationship_memory' AND memory_row_id = old.id;
END;

CREATE TRIGGER IF NOT EXISTS knowledge_facts_scope_ad AFTER DELETE ON knowledge_facts BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'knowledge_facts' AND memory_row_id = old.id;
END;
