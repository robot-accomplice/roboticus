# Memory, Ingestion, And Repair

Roboticus memory is runtime state. It affects continuity, recall, scheduled
work, and behavioral evidence. Treat it as production data unless you are using
an explicitly isolated test instance.

## Memory Tiers

Roboticus may use several memory shapes, including working context, episodic
memory, semantic memory, relationship memory, and derived indexes. Derived
indexes such as full-text search tables are rebuildable; authoritative user
history and configuration are not.

The agent should not rely on copied documentation chunks in semantic memory as
authoritative product knowledge. Product knowledge comes from source-backed
documentation snapshots and runtime evidence.

## Tiered Session History, Compaction, And Sibling Awareness

Session rehydration uses a bounded raw tail (`sessions.history_rehydration_messages`,
default `16`) paired with a structured compaction digest for older turns. The
compaction splice scans backward for the digest boundary anchor across sliding
windows, drops single-line assistant filler chaff, and deduplicates repeated
assistant echoes.

Every compaction parameter is configurable under `[compaction]` in `roboticus.toml`:

- `keep_recent_messages` (default `4`): verbatim tail preserved outside the digest.
- `budget_tokens` (default `1024`): token ceiling for the compacted digest.
- `max_previous_digest_runes` (default `600`): caps single-level previous-digest nesting.
- `deduplicate_assistant_echoes` (default `true`): drops repeated assistant statements across turns.
- `user_verbatim_max_runes` (default `240`; `< 0` disables): compresses long user turns into a constraint/entity spine.

Concurrent sessions for the same agent and scope share a short grounding notice
(`sessions.sibling_awareness_window_minutes`, default `30`; `< 0` disables) so
active and recently rotated sessions know what was just discussed or written to
memory.

## Forgetting Mistaken Recall (`forget_memory`)

Operators can instruct the agent to purge mistaken, outdated, or typo-corrupted
recall using the operator-only `forget_memory` tool (`core.AuthorityOperator`
required; blocked on read-only surfaces and autonomous runs). Authoritative rows
in `episodic_memory` and `semantic_memory` are marked `memory_state = 'superseded'`
(never hard-deleted), while their derived `memory_index` and `embeddings` entries
are removed so semantic search stops resurfacing them. The tool supports
`dry_run = true`, requires a `reason`, and enforces a `max_matches` blast-radius
ceiling (default `10`, max `25`).

## Built-in Text-Understanding (Embedding) Engine

Recall and semantic search depend on turning text into comparison vectors. Since
v1.2.0 roboticus ships its **own built-in engine** for this - a local process it
manages itself, running privately on your machine with nothing extra to install
and no external service. This is the default for new installs.

If you upgraded from an older install that still uses an external embedder (for
example Ollama), roboticus shows a one-time, plain-language notice on start
inviting you to switch. To switch, run:

```sh
roboticus config set memory.embedding_engine bundled-llama.cpp
```

then restart roboticus. To keep your current external setup, do nothing. The
configuration field is `memory.embedding_engine` (`bundled-llama.cpp`, or an external
provider such as `ollama` / `custom`); see
[configuration.md](../configuration.md). Keep one engine consistently so recall
comparisons stay in the same vector space.

## Ingestion

Ingestion turns files or content into searchable knowledge. It should preserve
provenance so the agent can distinguish:

- user-provided documents
- runtime memories
- source-backed product documentation
- generated or rebuildable indexes

If a document can be derived from source code or command help, do not store a
second authoritative copy. Improve the source or derivation path instead.

## Knowledge Graph

Roboticus derives a knowledge graph from memory so recall can span topics and
associate related entities, not just match nearest neighbors.

**Clustering.** A threshold-incremental cosine clustering pass groups memories by
their embeddings: each item joins the nearest existing centroid at or above the
threshold, or seeds a new cluster if none qualifies. It is deterministic in input
order (a stable ordering yields stable clusters run to run). The clustering is
rebuilt atomically during the consolidation pass, so cluster-aware recall and the
dashboard Memory cluster view always see current groupings. Cluster-aware recall
caps how many results come from any one cluster so a query spans topics rather
than saturating on one; it degrades to identical output when nothing is clustered
yet. Run it directly with `roboticus memory cluster`.

**Entity linking.** A conservative canonical key gives one graph node per entity
across surface-form variants. It folds case, collapses internal whitespace, trims
surrounding punctuation, and strips a single leading article - but it NEVER drops
content words, so "The Ledger" and "ledger" merge, while "ledger" and "ledger
service" stay distinct. The key drives node identity for the in-memory graph and
the Obsidian projection; stored `knowledge_facts` are unchanged, so entity
linking is non-destructive.

**Associative retrieval (HippoRAG prototype).** Where ordinary graph queries
answer "what is directly connected to X", associative retrieval surfaces entities
ASSOCIATED with a seed set even without a direct edge:

```bash
roboticus memory associate <entity> [entity...]
```

It runs Personalized PageRank (spreading activation) over the `knowledge_facts`
graph, treating relations as bidirectional. It is read-only and reuses the
existing graph - a v1.4.0 investigation prototype, not a new store.

**Obsidian vault projection.** `roboticus memory vault` projects `knowledge_facts`
into a rebuildable Markdown vault under `<agent workspace>/knowledge-graph`: one
note per entity, YAML frontmatter, and relations as `[[wikilinks]]`. The vault is
agent-owned and rebuilt wholesale, so a deleted entity does not linger. Entities
use the same canonical key as the in-memory graph, and `knowledge_facts` stay
authoritative - the vault is a projection, never the source of truth.

## Database Integrity

Database corruption can break recall, cron pickup, and release evidence.
Roboticus therefore treats integrity checks, verified backups, and rebuildable
derived repair as maintenance responsibilities.

Development and release tests must not run against the operator's normal
`~/.roboticus` state. Use a hydrated isolated test instance created from a
verified snapshot or a fresh isolated instance.

## Backups

A useful backup is a verified database snapshot, not a raw copy of a live WAL
database. Roboticus maintenance should use SQLite-safe snapshot mechanics and
record whether the backup passed verification.

If a test environment becomes dirty or corrupted, delete the test environment
and hydrate it again from the known-good archive. Do not restore over a running
production daemon.

## Repair

Repair behavior should distinguish:

- derived structures that can be rebuilt
- stale updater sidecars that can be removed safely
- locked files that require stopping the daemon and rerunning repair
- authoritative corruption that requires manual recovery

The mechanic command family is the operator-facing place for diagnostics and
repair. Release soaks and benchmarks may require a healthy test instance, but
they should not be the only mechanisms that discover corruption.
