-- Runtime compaction digest coverage: how many leading (older-window) source
-- messages the digest represents, so live consumption can splice
-- [digest + messages[source_messages:]] gap-free on an append-only session
-- (a fixed keep-recent tail risks losing turns added after the digest was made).
ALTER TABLE session_digests ADD COLUMN source_messages INTEGER NOT NULL DEFAULT 0;
