-- v1.2.0: porter stemming on memory_fts so recall matches morphological variants.
--
-- Memory-grounding RCA (seat_pref): a fact stored as "my preferred airplane seat
-- is 14C" was unretrievable when the agent reformulated the recall query as
-- "airplane seat preference". memory_fts used the default unicode61 tokenizer
-- (no stemming), and SanitizeFTSQuery builds an implicit-AND of the query tokens,
-- so the token "preference" could never match the stored token "preferred" and
-- the fact was lost — the agent then (honestly but unhelpfully) abstained.
--
-- Recreate the standalone FTS table with the porter tokenizer (both "preference"
-- and "preferred" stem to "prefer") and rebuild its corpus from every source
-- table. The mappings mirror the FTS sync triggers exactly; the triggers
-- reference memory_fts by name and keep working against the recreated table.

DROP TABLE IF EXISTS memory_fts;

CREATE VIRTUAL TABLE memory_fts USING fts5(
    content,
    category,
    source_table,
    source_id,
    tokenize = 'porter unicode61'
);

INSERT INTO memory_fts (content, category, source_table, source_id)
    SELECT content, classification, 'episodic_memory', id
      FROM episodic_memory;

INSERT INTO memory_fts (content, category, source_table, source_id)
    SELECT name || ': ' || steps, 'procedural', 'procedural_memory', id
      FROM procedural_memory;

INSERT INTO memory_fts (content, category, source_table, source_id)
    SELECT COALESCE(entity_name, '') || ': ' || COALESCE(interaction_summary, ''),
           'relationship', 'relationship_memory', id
      FROM relationship_memory;

INSERT INTO memory_fts (content, category, source_table, source_id)
    SELECT subject || ' ' || relation || ' ' || object, 'graph', 'knowledge_facts', id
      FROM knowledge_facts;

INSERT INTO memory_fts (content, source_table, source_id, category)
    SELECT COALESCE(category, '') || ' ' || COALESCE(key, '') || ': ' || value,
           'semantic_memory', id, category
      FROM semantic_memory;
