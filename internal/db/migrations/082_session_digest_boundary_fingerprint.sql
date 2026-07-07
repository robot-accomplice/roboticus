-- Runtime compaction digest coverage ANCHOR: the identity (content fingerprint) of
-- the last covered message. source_messages alone is a bare count, so a slid/reloaded
-- live window (messages aged out) would splice [digest + messages[source_messages:]]
-- at a stale index and DROP live, uncovered messages. The consumer verifies this
-- fingerprint at the expected boundary before splicing, and falls back to the ladder
-- on mismatch. Empty on legacy rows (treated as unsafe -> fall back).
ALTER TABLE session_digests ADD COLUMN boundary_fingerprint TEXT NOT NULL DEFAULT '';
