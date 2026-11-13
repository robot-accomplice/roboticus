-- Bind each mail_outbox claim to the content it was taken for, and record what became of it (KOP-326).
--
-- THE GAPS. The claim key alone said "some message was sent under this key", never WHICH message.
-- An approval for one message could not be shown to match the message that went out, and a key
-- reused for different content was indistinguishable from a legitimate retry. And a claim was
-- dropped after ANY send error, including errors that arrive after the server accepted the message,
-- so the retry sent the same message twice.
--
-- payload_hash is a sha256 of recipient, From, subject, body and (when present) approval id. It is
-- compared on a key conflict: the same hash is today's duplicate and is skipped, a different hash is
-- refused as one key used for two messages. Message-ID, Date and the threading headers are left out
-- of it because every attempt mints them fresh.
--
-- outcome is one of claimed, released, sent or unknown. A release is now an outcome rather than a
-- DELETE, so a failed attempt stays on record. 'unknown' means the body was written and the
-- server's final reply never arrived: only a human can say whether it was delivered, so hygiene
-- never age-prunes those rows (see hygiene_retention_age_rules.go).
--
-- outcome_detail holds the exact error text and outcome_at the time of the last outcome. They are
-- for root-cause analysis after the fact, when the log may have rotated.
--
-- ALL FOUR COLUMNS ARE NULLABLE. Rows written before this migration have no hash and no outcome. A
-- NULL hash on a conflict is treated as a match: the old claim cannot be compared, and suppressing a
-- possible duplicate is the safe reading for a message that was already claimed.
ALTER TABLE mail_outbox ADD COLUMN payload_hash TEXT;
ALTER TABLE mail_outbox ADD COLUMN outcome TEXT;
ALTER TABLE mail_outbox ADD COLUMN outcome_detail TEXT;
ALTER TABLE mail_outbox ADD COLUMN outcome_at TEXT;
