CREATE TABLE IF NOT EXISTS inbound_message_receipts (
    platform TEXT NOT NULL,
    chat_id TEXT NOT NULL,
    message_id TEXT NOT NULL,
    delivery_count INTEGER NOT NULL DEFAULT 1,
    first_seen_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    last_seen_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%SZ','now')),
    PRIMARY KEY (platform, chat_id, message_id)
);

CREATE INDEX IF NOT EXISTS idx_inbound_message_receipts_last_seen
    ON inbound_message_receipts(last_seen_at DESC);
