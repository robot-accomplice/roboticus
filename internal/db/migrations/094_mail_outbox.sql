-- Outbound mail dedup (KOP-110 (#344)). Email had none: every Send minted a fresh random Message-ID and
-- nothing was checked against a prior send, so any retry of a turn that already sent mail produced
-- a second, fully distinct email to the same recipient, undetectable by the framework.
--
-- The claim is taken BEFORE the SMTP dial and the row is the claim. The window being closed is a
-- successful handoff followed by a crash, so a table that recorded sends AFTER the fact would be
-- blind to exactly the failure it exists for.
--
-- The PRIMARY KEY is the mechanism, not a lookup optimization: the INSERT either wins the claim or
-- conflicts, in one statement, with no read-then-write race between two senders.
--
-- recipient and created_at are for the operator, not the logic: when a duplicate is suppressed they
-- are what answers "which message, to whom, when" without reading a log that may have rotated.
CREATE TABLE IF NOT EXISTS mail_outbox (
    idempotency_key TEXT PRIMARY KEY,
    recipient       TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (datetime('now'))
);
