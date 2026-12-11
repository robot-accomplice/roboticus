-- Other names of an entity: nicknames, short and full forms, handles (dreaming plan F5).
--
-- WHY. People have nicknames. "Ashley" and "Ashley Machen" became two contacts, and "Jon.Machen"
-- (a handle of the principal) became a contact. The entity typing request now lists the names
-- memory knows, and the model says when a name is another form of one of them. The alias is kept
-- here, so the same form resolves without the model next time.
--
-- entity_table: relationship_memory | place_memory | principal; entity_key: the row's entity_id
-- or place_id, or 'principal'. fact_id: the fact the alias was found in; the alias goes with it
-- when its session is deleted.
CREATE TABLE IF NOT EXISTS entity_aliases (
    entity_table TEXT NOT NULL,
    alias_key TEXT NOT NULL,
    alias_name TEXT NOT NULL,
    entity_key TEXT NOT NULL,
    fact_id TEXT NOT NULL,
    created_at TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (entity_table, alias_key)
);
CREATE INDEX IF NOT EXISTS idx_entity_aliases_fact ON entity_aliases(fact_id);
CREATE INDEX IF NOT EXISTS idx_entity_aliases_entity ON entity_aliases(entity_table, entity_key);
