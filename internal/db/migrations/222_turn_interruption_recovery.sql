-- KOP-397: record channel, reply recipient, input snippet, and recovery-notice timestamp
-- on interrupted turns so the next daemon start can notify the user instead of silently
-- dropping an in-flight turn across a restart.
ALTER TABLE turn_interruptions ADD COLUMN channel TEXT NOT NULL DEFAULT '';
ALTER TABLE turn_interruptions ADD COLUMN reply_recipient TEXT NOT NULL DEFAULT '';
ALTER TABLE turn_interruptions ADD COLUMN input_content TEXT NOT NULL DEFAULT '';
ALTER TABLE turn_interruptions ADD COLUMN notice_sent_at TEXT NOT NULL DEFAULT '';
