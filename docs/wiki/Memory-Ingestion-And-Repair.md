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

## Built-in Text-Understanding (Embedding) Engine

Recall and semantic search depend on turning text into comparison vectors. Since
v1.2.0 roboticus ships its **own built-in engine** for this — a local process it
manages itself, running privately on your machine with nothing extra to install
and no external service. This is the default for new installs.

If you upgraded from an older install that still uses an external embedder (for
example Ollama), roboticus shows a one-time, plain-language notice on start
inviting you to switch. To switch, run:

```sh
roboticus config set memory.embedding_engine bundled
```

then restart roboticus. To keep your current external setup, do nothing. The
configuration field is `memory.embedding_engine` (`bundled`, or an external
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
