-- One row per inbound email recording how its sender was authenticated (KOP-324).
--
-- Whether an email really came from the domain in its From header decides whether the sender may
-- reach more than Peer authority. This row is the evidence for that decision: which provider header
-- was read, what it said, what the local DKIM check found, and why the verdict came out as it did.
--
-- HEADER IS THE EXACT BYTES of the provider Authentication-Results header that was used, folds
-- included. It is empty when no header from the configured authserv-id was found. The raw message
-- itself is never stored: it can hold the whole body and every header, and only the verdict needs
-- to outlive the turn.
--
-- authenticated = 1 only when the provider's DMARC result is pass and aligned AND a local DKIM
-- signature passed and aligned. reason says which check decided. authserv_id is what the provider
-- header was matched against, so an empty value shows the operator had not configured it.
-- local_dkim is a JSON array of the local DKIM results, one per signature.
CREATE TABLE IF NOT EXISTS inbound_sender_auth (
    id               TEXT PRIMARY KEY,
    platform         TEXT NOT NULL,
    chat_id          TEXT NOT NULL,
    message_id       TEXT NOT NULL,
    authserv_id      TEXT NOT NULL,
    spf              TEXT NOT NULL,
    dkim             TEXT NOT NULL,
    dmarc            TEXT NOT NULL,
    header_from_domain TEXT NOT NULL,
    from_domain      TEXT NOT NULL,
    aligned          INTEGER NOT NULL,
    authenticated    INTEGER NOT NULL,
    reason           TEXT NOT NULL,
    local_dkim       TEXT NOT NULL,
    header           TEXT NOT NULL,
    recorded_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now'))
);

CREATE INDEX IF NOT EXISTS idx_inbound_sender_auth_message
    ON inbound_sender_auth(platform, chat_id, message_id);
