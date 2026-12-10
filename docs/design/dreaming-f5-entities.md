# Dreaming F5: people, organizations and places

Issue #32, dreaming plan finding F5. Status: built (migration 207).

## Problem

Relationships come only from `@name` mentions. People named in natural speech create no row.
`relationship_memory` has 0 rows. Fact extraction now stores the facts the principal states, but
nothing records who and what those facts are about.

## Decisions

1. People and organizations go in `relationship_memory`. Agency reads this table for "consider
   reaching out" candidates, and a person or an organization can be reached.
2. Places go in a new table, `place_memory`. A place cannot be reached, so it stays out of the
   contact table.
3. A place is related to the people and organizations, and to the principal, through a link
   table, `entity_links`. Each link names the fact it came from.
4. The principal is never a contact. `memory.principal_names` lists the names of the principal.
   A name in that list, and "the principal", resolve to the principal.
5. The fact extraction prompt does not change. Each prompt change so far changed how the model
   worded the other facts, and recall fell. Entities come from a separate request.

## Entity step (idle curation, after fact extraction)

1. Read the extracted facts that have no entity record yet (`entity_typing_log`), up to a
   per-run limit.
2. Send their sentences, with ids, in one request to the maintenance model. The reply lists, for
   each fact, the named entities in it: name and type (person, organization, place). The prompt
   says: list only names that a sentence states, never a description ("a hotel in Madeira" is
   not a name; "Madeira" is).
3. For each person or organization: upsert `relationship_memory` (entity id = the normalized
   name, source `fact`). For each place: upsert `place_memory`. Record each entity in
   `entity_mentions` with the fact. The count of a row is the number of facts that name it.
4. No summary text is stored on these rows. Recall reads the latest fact sentences through
   `entity_mentions`, so deleting a session removes its text from every entity at once.
5. For each fact that names a place and a person, an organization or the principal: write a link
   from that entity to the place. The relation is the fact's predicate.
6. Record the fact in `entity_typing_log` with the request, the reply, the status and the
   duration, as fact extraction does.

The step yields to a turn and retries a failed reply up to the attempt limit, with the same
mechanism as fact extraction.

## Tables

- `place_memory`: id, place_id (unique, normalized name), place_name, mention_count,
  last_mentioned, created_at, updated_at. FTS and scope triggers match `relationship_memory`.
- `entity_mentions`: entity_table, entity_key, fact_id.
- `entity_links`: from_table (`relationship_memory` or `principal`), from_key, relation,
  place_key, fact_id, created_at.
- `entity_typing_log`: fact_id (primary key), status, attempts, model, request, response, error,
  duration_ms, updated_at.

Deleting a session deletes its facts. The cascade also deletes their mentions, links and log
rows. A place or a contact row from facts stays while another fact names it, and is counted again.
A contact from an @name mention is not changed.

## Recall

The relationship tier serves both tables: both are the entities memory knows, and a separate tier
would change the recall router weights. A place is served when the query names it (whole words).
Each contact and place comes with its latest facts (`memory.entity_context_facts`) and its links.

## Measurement

On a store copy: the recall evaluation (117 cases, 2,048 and 8,192 tokens) before and after,
and the rows written. Check by hand that no contact row is the principal, a place or a
description.

## Measured (2026-12-10)

The same store copy as the fact extraction measurements, with photo facts and reply rows retired.
The entity step typed all 78 facts with no failed reply.

| | Before F5 | With F5 |
|---|---|---|
| recall @2048 | 101/117 | 101/117 |
| recall @8192 | 107/117 | 109/117 |

- Gained: `flight-number/fr` and `return-date/fr` at 8,192 tokens. Lost: none.
- Rows: 8 contacts (Ashley named in 8 facts), 12 places (Geneva 7, Madeira 6, Funchal 3), and
  links from the principal to the places of each trip fact.
- Defect found and fixed: "Jon.Machen" became a contact, because a principal name matched only
  as an exact string. A name is now the principal when all its words are words of
  `memory.principal_names`.
- Open: the hotel is both a contact (as an organization) and a place. "Ashley" and "Ashley
  Machen" are two contacts. A link takes the relation of its fact, so easyJet is linked to Geneva
  by "is traveling on flight". "São Paulo" comes from a photo description that guessed the place.
