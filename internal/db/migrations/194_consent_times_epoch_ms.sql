-- consent_requests.expires_at and resolved_at become INTEGER epoch milliseconds (KOP-434).
--
-- The Go code wrote expires_at as RFC3339 text ("...T...Z") and compared it with
-- datetime('now') text ("... ..."). Text compare puts 'T' after ' ', so a consent
-- stayed valid until the UTC date changed, not for 5 minutes.
--
-- SQLite cannot change a column type, so each column is copied into a new INTEGER
-- column, dropped, and the new column takes its name. strftime('%s') reads both text
-- formats. A value it cannot read becomes NULL; a NULL expires_at never passes the
-- "expires_at > now" check, so such a consent counts as expired (fail closed).
--
-- created_at stays TEXT here. The retention prune compares created_at with a text
-- cutoff, and an INTEGER is always less than TEXT in SQLite, so converting it alone
-- would prune every consent row. It changes with the retention path.
--
-- The baseline DDL in internal/db/schema_ddl.go keeps the TEXT columns. A fresh
-- install starts below this version and runs this file too.
ALTER TABLE consent_requests ADD COLUMN expires_at_ms INTEGER;
ALTER TABLE consent_requests ADD COLUMN resolved_at_ms INTEGER;
UPDATE consent_requests SET expires_at_ms = CAST(strftime('%s', expires_at) AS INTEGER) * 1000 WHERE expires_at IS NOT NULL;
UPDATE consent_requests SET resolved_at_ms = CAST(strftime('%s', resolved_at) AS INTEGER) * 1000 WHERE resolved_at IS NOT NULL;
ALTER TABLE consent_requests DROP COLUMN expires_at;
ALTER TABLE consent_requests DROP COLUMN resolved_at;
ALTER TABLE consent_requests RENAME COLUMN expires_at_ms TO expires_at;
ALTER TABLE consent_requests RENAME COLUMN resolved_at_ms TO resolved_at;
