package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// Entity tables and the principal marker (migration 207, dreaming plan F5).
const (
	EntityTableContact   = "relationship_memory"
	EntityTablePlace     = "place_memory"
	EntityTablePrincipal = "principal"
	// EntitySourceFact marks a relationship_memory row that fact extraction wrote.
	EntitySourceFact = "fact"
)

// EntityFact is one extracted fact that waits for entity typing.
type EntityFact struct {
	FactID, Sentence, Subject, Relation string
	At                                  string
	Attempts                            int
}

// PendingEntityFacts returns up to limit extracted facts (knowledge_facts from session messages)
// that have no entity typing record, or a failed one with fewer than maxAttempts attempts, oldest
// message first, all from the session of the oldest. At is the time of the message. One request holds one session's facts: its log rows
// keep the request text, and deleting the session deletes them all.
func (r *FactRepository) PendingEntityFacts(ctx context.Context, limit, maxAttempts int) ([]EntityFact, error) {
	rows, err := r.store.QueryContext(ctx,
		`WITH pending AS (
		   SELECT k.id, s.value, k.subject, k.relation, m.created_at AS at_ms,
		          datetime(m.created_at / 1000, 'unixepoch') AS created_at, COALESCE(l.attempts, 0) AS attempts, m.session_id
		     FROM knowledge_facts k
		     JOIN semantic_memory s ON s.id = k.semantic_id
		     JOIN session_messages m ON m.id = k.source_id
		     LEFT JOIN entity_typing_log l ON l.fact_id = k.id
		    WHERE k.source_table = 'session_messages'
		      AND (l.fact_id IS NULL OR (l.status <> ?1 AND l.attempts < ?2)))
		 SELECT id, value, subject, relation, created_at, attempts FROM pending
		  WHERE session_id = (SELECT session_id FROM pending ORDER BY at_ms, id LIMIT 1)
		  ORDER BY at_ms, id
		  LIMIT ?3`, ExtractionStatusOK, maxAttempts, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []EntityFact
	for rows.Next() {
		var f EntityFact
		if err := rows.Scan(&f.FactID, &f.Sentence, &f.Subject, &f.Relation, &f.At, &f.Attempts); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// Entity is a person, an organization or a place that a fact names.
type Entity struct {
	Table, Key, Name string
}

// EntityLink relates a place to a contact or to the principal, by one fact.
type EntityLink struct {
	FromTable, FromKey, Relation, PlaceKey string
}

// EntityAlias is another name of an entity: a nickname, a short or full form, a handle.
type EntityAlias struct {
	Table, AliasKey, AliasName, EntityKey string
}

// EntityTypingRecord is one entity_typing_log row, with what the fact names.
type EntityTypingRecord struct {
	FactID, Status, Model, Request, Response, Error, At string
	Attempts                                            int
	Millis                                              int64
	Entities                                            []Entity
	Links                                               []EntityLink
	Aliases                                             []EntityAlias
}

// CommitEntityTyping writes, in one transaction, the entities and links of each record whose
// status is ok, and every record's log row. A fact deleted since it was read (its session was
// deleted) writes nothing.
func (r *FactRepository) CommitEntityTyping(ctx context.Context, recs []EntityTypingRecord) error {
	return r.store.InTx(ctx, func(tx *sql.Tx) error {
		touched := map[Entity]bool{}
		for _, rec := range recs {
			var n int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM knowledge_facts WHERE id = ?`, rec.FactID).Scan(&n); err != nil {
				return err
			}
			if n == 0 {
				continue
			}
			if rec.Status == ExtractionStatusOK {
				for _, e := range rec.Entities {
					if err := upsertEntity(ctx, tx, e, rec.At); err != nil {
						return err
					}
					if _, err := tx.ExecContext(ctx,
						`INSERT OR IGNORE INTO entity_mentions (entity_table, entity_key, fact_id) VALUES (?, ?, ?)`,
						e.Table, e.Key, rec.FactID); err != nil {
						return err
					}
					touched[Entity{Table: e.Table, Key: e.Key}] = true
				}
				for _, a := range rec.Aliases {
					if _, err := tx.ExecContext(ctx,
						`INSERT OR IGNORE INTO entity_aliases (entity_table, alias_key, alias_name, entity_key, fact_id) VALUES (?, ?, ?, ?, ?)`,
						a.Table, a.AliasKey, a.AliasName, a.EntityKey, rec.FactID); err != nil {
						return err
					}
				}
				for _, l := range rec.Links {
					if _, err := tx.ExecContext(ctx,
						`INSERT OR IGNORE INTO entity_links (from_table, from_key, relation, place_key, fact_id) VALUES (?, ?, ?, ?, ?)`,
						l.FromTable, l.FromKey, l.Relation, l.PlaceKey, rec.FactID); err != nil {
						return err
					}
				}
			}
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO entity_typing_log (fact_id, status, attempts, model, request, response, error, duration_ms, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, datetime('now'))
				 ON CONFLICT(fact_id) DO UPDATE SET status = excluded.status, attempts = excluded.attempts,
				   model = excluded.model, request = excluded.request, response = excluded.response,
				   error = excluded.error, duration_ms = excluded.duration_ms, updated_at = excluded.updated_at`,
				rec.FactID, rec.Status, rec.Attempts, rec.Model, rec.Request, rec.Response, rec.Error, rec.Millis); err != nil {
				return err
			}
		}
		for e := range touched {
			if err := recountEntity(ctx, tx, e); err != nil {
				return err
			}
		}
		return nil
	})
}

func upsertEntity(ctx context.Context, tx *sql.Tx, e Entity, at string) error {
	switch e.Table {
	case EntityTableContact:
		// A row from an @name mention keeps its source, trust and count.
		_, err := tx.ExecContext(ctx,
			`INSERT INTO relationship_memory (id, entity_id, entity_name, interaction_count, last_interaction, source)
			 VALUES (?, ?, ?, 0, ?, ?)
			 ON CONFLICT(entity_id) DO UPDATE SET
			   last_interaction = MAX(COALESCE(last_interaction, ''), excluded.last_interaction),
			   updated_at = datetime('now')`,
			NewID(), e.Key, e.Name, at, EntitySourceFact)
		return err
	case EntityTablePlace:
		_, err := tx.ExecContext(ctx,
			`INSERT INTO place_memory (id, place_id, place_name, last_mentioned) VALUES (?, ?, ?, ?)
			 ON CONFLICT(place_id) DO UPDATE SET
			   last_mentioned = MAX(COALESCE(last_mentioned, ''), excluded.last_mentioned),
			   updated_at = datetime('now')`,
			NewID(), e.Key, e.Name, at)
		return err
	}
	return fmt.Errorf("entity table %q", e.Table)
}

// recountSQL sets the count of a fact-written entity row to the facts that name it.
var recountSQL = map[string]string{
	EntityTableContact: `UPDATE relationship_memory SET interaction_count =
	    (SELECT COUNT(*) FROM entity_mentions WHERE entity_table = 'relationship_memory' AND entity_key = ?1)
	  WHERE entity_id = ?1 AND source = 'fact'`,
	EntityTablePlace: `UPDATE place_memory SET mention_count =
	    (SELECT COUNT(*) FROM entity_mentions WHERE entity_table = 'place_memory' AND entity_key = ?1)
	  WHERE place_id = ?1`,
}

func recountEntity(ctx context.Context, tx *sql.Tx, e Entity) error {
	_, err := tx.ExecContext(ctx, recountSQL[e.Table], e.Key)
	return err
}

// entityFactsOfSessionSQL selects the extracted facts of the session ?1.
const entityFactsOfSessionSQL = `SELECT id FROM knowledge_facts WHERE source_table = 'session_messages'
	   AND source_id IN (SELECT id FROM session_messages WHERE session_id = ?1)`

// entityCascade is the part of the session delete that removes what entity typing wrote for the
// session's facts. It runs before knowledge_facts is deleted. An entity row that no fact names
// any more goes; the others are counted again. A contact row from an @name mention stays.
var entityCascade = []struct{ label, sql string }{
	{"entity_links", `DELETE FROM entity_links WHERE fact_id IN (` + entityFactsOfSessionSQL + `)`},
	{"entity_aliases", `DELETE FROM entity_aliases WHERE fact_id IN (` + entityFactsOfSessionSQL + `)`},
	{"entity_typing_log", `DELETE FROM entity_typing_log WHERE fact_id IN (` + entityFactsOfSessionSQL + `)`},
	{"entity_mentions", `DELETE FROM entity_mentions WHERE fact_id IN (` + entityFactsOfSessionSQL + `)`},
	{"place_memory", `DELETE FROM place_memory WHERE place_id NOT IN
	   (SELECT entity_key FROM entity_mentions WHERE entity_table = 'place_memory')`},
	{"fact contacts", `DELETE FROM relationship_memory WHERE source = 'fact' AND entity_id NOT IN
	   (SELECT entity_key FROM entity_mentions WHERE entity_table = 'relationship_memory')`},
	{"place counts", `UPDATE place_memory SET mention_count =
	   (SELECT COUNT(*) FROM entity_mentions m WHERE m.entity_table = 'place_memory' AND m.entity_key = place_memory.place_id)`},
	{"contact counts", `UPDATE relationship_memory SET interaction_count =
	   (SELECT COUNT(*) FROM entity_mentions m WHERE m.entity_table = 'relationship_memory' AND m.entity_key = relationship_memory.entity_id)
	  WHERE source = 'fact'`},
}

// EntityContext is what recall shows with a contact or a place: the latest facts that name it, and
// the entities linked to it.
type EntityContext struct {
	Facts   []string
	Aliases []string
	Links   []string // "relation place" for a contact; "name relation" for a place
}

// ContactContext returns up to n of the latest fact sentences that name the contact (the
// relationship_memory row rowID), and its linked places.
func (r *FactRepository) ContactContext(ctx context.Context, rowID string, n int) (EntityContext, error) {
	var entityID string
	if err := r.store.QueryRowContext(ctx, `SELECT entity_id FROM relationship_memory WHERE id = ?`, rowID).Scan(&entityID); err != nil {
		return EntityContext{}, err
	}
	return r.entityContext(ctx, EntityTableContact, entityID, n,
		`SELECT DISTINCT l.relation || ' ' || p.place_name FROM entity_links l
		   JOIN place_memory p ON p.place_id = l.place_key
		  WHERE l.from_table = 'relationship_memory' AND l.from_key = ? LIMIT ?`)
}

// PlaceContext returns up to n of the latest fact sentences that name the place, and the contacts
// and principal linked to it.
func (r *FactRepository) PlaceContext(ctx context.Context, placeID string, n int) (EntityContext, error) {
	return r.entityContext(ctx, EntityTablePlace, placeID, n,
		`SELECT DISTINCT COALESCE(c.entity_name, 'the principal') || ' ' || l.relation FROM entity_links l
		   LEFT JOIN relationship_memory c ON l.from_table = 'relationship_memory' AND c.entity_id = l.from_key
		  WHERE l.place_key = ? LIMIT ?`)
}

func (r *FactRepository) entityContext(ctx context.Context, table, key string, n int, linksSQL string) (EntityContext, error) {
	var out EntityContext
	var err error
	if out.Facts, err = r.strings(ctx,
		`SELECT s.value FROM entity_mentions m
		   JOIN knowledge_facts k ON k.id = m.fact_id
		   JOIN semantic_memory s ON s.id = k.semantic_id
		  WHERE m.entity_table = ? AND m.entity_key = ? AND s.memory_state = 'active'
		  ORDER BY k.created_at DESC LIMIT ?`, table, key, n); err != nil {
		return out, err
	}
	if out.Links, err = r.strings(ctx, linksSQL, key, n); err != nil {
		return out, err
	}
	out.Aliases, err = r.strings(ctx,
		`SELECT alias_name FROM entity_aliases WHERE entity_table = ? AND entity_key = ? ORDER BY alias_name LIMIT ?`, table, key, n)
	return out, err
}

func (r *FactRepository) strings(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := r.store.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// PlaceRow is one place_memory row, for recall.
type PlaceRow struct {
	ID, PlaceID, Name, LastMentioned string
	Mentions                         int
	AgeDays                          float64
}

// PlaceByID reads one place for recall; ok is false when there is none.
func (r *FactRepository) PlaceByID(ctx context.Context, id string) (PlaceRow, bool, error) {
	rows, err := r.places(ctx, `WHERE id = ?`, id)
	if err != nil || len(rows) == 0 {
		return PlaceRow{}, false, err
	}
	return rows[0], true, nil
}

// PlacesNamed returns up to limit places whose name contains like (any case), most named first.
func (r *FactRepository) PlacesNamed(ctx context.Context, like string, limit int) ([]PlaceRow, error) {
	return r.places(ctx, `WHERE place_name LIKE ? ORDER BY mention_count DESC LIMIT ?`, "%"+like+"%", limit)
}

func (r *FactRepository) places(ctx context.Context, where string, args ...any) ([]PlaceRow, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT id, place_id, place_name, mention_count, COALESCE(last_mentioned, ''),
		        julianday('now') - julianday(updated_at)
		   FROM place_memory `+where, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []PlaceRow
	for rows.Next() {
		var p PlaceRow
		if err := rows.Scan(&p.ID, &p.PlaceID, &p.Name, &p.Mentions, &p.LastMentioned, &p.AgeDays); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// EntityKey normalizes a name to the key of its entity row: lower case, single spaces.
func EntityKey(name string) string {
	return strings.ToLower(strings.Join(strings.Fields(name), " "))
}

// PlacesInText returns up to limit places whose name occurs in text as whole words, most named
// first. A question names a place inside a sentence ("what is the weather in Madeira"), so the
// match runs from the name to the text.
func (r *FactRepository) PlacesInText(ctx context.Context, text string, limit int) ([]PlaceRow, error) {
	norm := " " + strings.Join(strings.FieldsFunc(EntityKey(text), notWordRune), " ") + " "
	rows, err := r.places(ctx, `WHERE instr(?, place_id) > 0 OR instr(?, place_id) > 0 ORDER BY mention_count DESC`, EntityKey(text), norm)
	if err != nil {
		return nil, err
	}
	var out []PlaceRow
	for _, p := range rows {
		key := " " + strings.Join(strings.FieldsFunc(p.PlaceID, notWordRune), " ") + " "
		if strings.Contains(norm, key) && len(out) < limit {
			out = append(out, p)
		}
	}
	return out, nil
}

func notWordRune(r rune) bool {
	return !unicode.IsLetter(r) && !unicode.IsDigit(r)
}

// KnownEntities returns up to n entity names memory holds, most named first, for the entity typing
// request: contacts written from facts, then places.
func (r *FactRepository) KnownEntities(ctx context.Context, n int) ([]Entity, error) {
	rows, err := r.store.QueryContext(ctx,
		`SELECT table_name, key, name FROM (
		   SELECT 'relationship_memory' AS table_name, entity_id AS key, entity_name AS name, interaction_count AS n
		     FROM relationship_memory WHERE source = 'fact'
		   UNION ALL
		   SELECT 'place_memory', place_id, place_name, mention_count FROM place_memory)
		  ORDER BY n DESC, name LIMIT ?`, n)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Entity
	for rows.Next() {
		var e Entity
		if err := rows.Scan(&e.Table, &e.Key, &e.Name); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// LookupEntity resolves a name key to the entity memory already holds under it: an alias first,
// then a contact, then a place. ok is false for a name memory does not hold.
func (r *FactRepository) LookupEntity(ctx context.Context, key string) (Entity, bool, error) {
	var e Entity
	err := r.store.QueryRowContext(ctx,
		`SELECT entity_table, entity_key FROM (
		   SELECT entity_table, entity_key, 0 AS rank FROM entity_aliases WHERE alias_key = ?1
		   UNION ALL SELECT 'relationship_memory', entity_id, 1 FROM relationship_memory WHERE entity_id = ?1
		   UNION ALL SELECT 'place_memory', place_id, 2 FROM place_memory WHERE place_id = ?1)
		  ORDER BY rank LIMIT 1`, key).Scan(&e.Table, &e.Key)
	if errors.Is(err, sql.ErrNoRows) {
		return Entity{}, false, nil
	}
	return e, err == nil, err
}
