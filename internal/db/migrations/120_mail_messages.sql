-- Mail thread model keyed by Message-ID (KOP-293 gap 4).
--
-- WHY A TABLE. A reply threads from the newest message with its correspondent. The in-memory map
-- that did this was lost on restart, so the first reply after a restart started a new thread in
-- the other party's client. This table keeps that state across a restart.
--
-- One row per Message-ID. INSERT OR IGNORE keeps the FIRST record: a poll can see one message
-- twice, and the second sight must not make an old message the newest.
--
-- Inbound rows are written only after the sender allowlist, so a stranger cannot set the
-- In-Reply-To of the next message the engine sends. Outbound rows are written only after the SMTP
-- server accepts the message, so a message that never left cannot become a parent.
--
-- ACCOUNTS (KOP-293 gap 2). account is the configured mail account name; '' is the primary.
-- Each mailbox threads on its own, and one Message-ID can reach two accounts (a Cc to both), so
-- the key is (account, message_id).
--
-- refs is the References chain, space-separated <id> tokens (an id cannot hold a space).
--
-- RETENTION. Age-bounded (agedTelemetryTables). Each reply carries its own References, so a pruned
-- row costs at most one new thread for a correspondent who has been silent past the window.
CREATE TABLE IF NOT EXISTS mail_messages (
    account       TEXT NOT NULL DEFAULT '',
    message_id    TEXT NOT NULL,
    thread_id     TEXT NOT NULL,
    direction     TEXT NOT NULL CHECK(direction IN ('inbound', 'outbound')),
    correspondent TEXT NOT NULL,
    in_reply_to   TEXT NOT NULL DEFAULT '',
    refs          TEXT NOT NULL DEFAULT '',
    subject       TEXT NOT NULL DEFAULT '',
    created_at    TEXT NOT NULL DEFAULT (datetime('now')),
    PRIMARY KEY (account, message_id)
);
CREATE INDEX IF NOT EXISTS idx_mail_messages_correspondent ON mail_messages(account, correspondent, created_at);
