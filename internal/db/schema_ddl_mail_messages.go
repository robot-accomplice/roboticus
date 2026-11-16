// Code organization: part of package db, split from schema_ddl.go, which is past the 500-line cap
// and may not grow (TestSlopRatchet_OversizedFilesDoNotGrow). initSchema runs this after schemaDDL.
package db

// schemaDDLMailMessages is the baseline DDL for mail_messages (KOP-293 gap 4). It mirrors
// migrations/120_mail_messages.sql, which carries the rationale.
const schemaDDLMailMessages = `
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
`
