-- People, organizations and places named in extracted facts (dreaming plan F5, issue #32).
--
-- WHY. relationship_memory took rows only from @name mentions, so it was empty. Curation now asks
-- the maintenance model which people, organizations and places each extracted fact names.
-- People and organizations go in relationship_memory (agency reads it for contacts). Places go in
-- place_memory: a place cannot be contacted. entity_links relates a place to the people,
-- organizations and principal that a fact connects to it.
--
-- No summary text is stored on these rows. Recall reads the sentences of the facts that name an
-- entity (entity_mentions) when it serves the entity, so deleting a session removes its text from
-- every entity at once.

-- source: NULL for a row from an @name mention, 'fact' for a row from fact extraction.
ALTER TABLE relationship_memory ADD COLUMN source TEXT;

CREATE TABLE IF NOT EXISTS place_memory (
    id TEXT PRIMARY KEY,
    place_id TEXT NOT NULL UNIQUE,
    place_name TEXT NOT NULL,
    mention_count INTEGER NOT NULL DEFAULT 0,
    last_mentioned TEXT,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);

CREATE TRIGGER IF NOT EXISTS place_memory_ai AFTER INSERT ON place_memory BEGIN
    INSERT INTO memory_fts(content, category, source_table, source_id)
    VALUES (new.place_name, 'place', 'place_memory', new.id);
END;
CREATE TRIGGER IF NOT EXISTS place_memory_ad AFTER DELETE ON place_memory BEGIN
    DELETE FROM memory_fts WHERE source_table = 'place_memory' AND source_id = old.id;
END;
CREATE TRIGGER IF NOT EXISTS place_memory_scope_ad AFTER DELETE ON place_memory BEGIN
    DELETE FROM memory_scope WHERE memory_layer = 'place_memory' AND memory_row_id = old.id;
END;

-- One row for each entity a fact names. entity_table: relationship_memory | place_memory;
-- entity_key: the row's entity_id or place_id.
CREATE TABLE IF NOT EXISTS entity_mentions (
    entity_table TEXT NOT NULL,
    entity_key TEXT NOT NULL,
    fact_id TEXT NOT NULL,
    PRIMARY KEY (entity_table, entity_key, fact_id)
);
CREATE INDEX IF NOT EXISTS idx_entity_mentions_fact ON entity_mentions(fact_id);

-- A place related to a person, an organization or the principal by a fact.
-- from_table: relationship_memory | principal; from_key: the entity_id, or 'principal'.
CREATE TABLE IF NOT EXISTS entity_links (
    from_table TEXT NOT NULL,
    from_key TEXT NOT NULL,
    relation TEXT NOT NULL,
    place_key TEXT NOT NULL,
    fact_id TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (from_table, from_key, relation, place_key, fact_id)
);
CREATE INDEX IF NOT EXISTS idx_entity_links_place ON entity_links(place_key);
CREATE INDEX IF NOT EXISTS idx_entity_links_fact ON entity_links(fact_id);

-- One row for each extracted fact curation has sent for entity typing, with the record to find the
-- cause of a wrong entity: the request, the reply, the model and the time.
--   status: ok | error | cancelled ('cancelled': a turn started, not an attempt)
CREATE TABLE IF NOT EXISTS entity_typing_log (
    fact_id TEXT PRIMARY KEY,
    status TEXT NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    model TEXT,
    request TEXT,
    response TEXT,
    error TEXT,
    duration_ms INTEGER NOT NULL DEFAULT 0,
    updated_at TEXT NOT NULL DEFAULT (datetime('now'))
);
