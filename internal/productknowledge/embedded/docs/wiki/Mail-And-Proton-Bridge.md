# Mail And Proton Bridge

Kopos mail support is built around ordinary mail protocols:

- IMAP for receiving mail.
- POP3 for receiving mail from simpler inboxes.
- SMTP for sending mail.
- Read-only inbox summarization: the agent reads recent IMAP messages on demand
  without consuming or marking them, so it can summarize the mailbox (see
  "Reading And Summarizing The Inbox").

Kopos treats mail as a runtime service. Dashboard routes, scheduler jobs,
agency actions, and channel connectors should not implement their own mail
logic.

## Proton Bridge

Proton Bridge exposes Proton Mail as local IMAP and SMTP services. Kopos
does not need a special Proton provider for this. Configure Kopos with the
host, ports, username, and bridge password shown by Proton Bridge.

Example:

```toml
[channels.email]
enabled = true
imap_host = "127.0.0.1"
imap_port = 1143
smtp_host = "127.0.0.1"
smtp_port = 1025
username = "your-proton-address@example.com"
from_address = "your-proton-address@example.com"
```

Store the bridge password in the Kopos keystore:

```sh
kopos keystore set email_password
```

Use the actual values shown by your Proton Bridge app. The ports above are
examples, not universal defaults.

## Live Smoke Test

Use an isolated Kopos home when validating mail during development or
release drills. The smoke command uses the same runtime mail service as the
daemon:

```sh
kopos channels mail-smoke --poll --protocol imap
kopos channels mail-smoke --poll --protocol imap --imap-search all --subject-filter "Kopos Test"
kopos channels mail-smoke --poll --protocol pop3
kopos channels mail-smoke --send-to test-recipient@example.com --subject "Kopos mail smoke"
```

`--protocol imap` and `--protocol pop3` force the receive endpoint being tested.
SMTP is exercised when `--send-to` is provided. The command prints structured
evidence including endpoint, protocol, search mode, searched message count,
subject-filter skip count, sent state, received count, and any typed failure.

IMAP smoke defaults to `--imap-search unseen`, matching daemon polling behavior.
For release drills or mailbox clients that may mark messages read, use
`--imap-search all --subject-filter "<unique subject>"` so the proof command can
find the specific test message without depending on unread state.

`allowed_senders` is optional for mail. When it is empty, Kopos accepts mail
delivered to the configured mailbox. When populated, matching is performed
against the normalized email address from the `From:` header, so
`"Jon <jon@example.com>"` matches `jon@example.com`.

## Reading And Summarizing The Inbox

Beyond receiving messages addressed to it as a channel, the agent can read and
summarize recent mail from the configured IMAP mailbox on demand - for example,
"summarize my last 10 days of email." This is exposed as the `read_inbox` tool
and is available only when IMAP email is configured (`[channels.email]` with an
`imap_host`).

It is strictly read-only: messages are fetched with IMAP `BODY.PEEK`, so reading
the inbox for a summary never marks mail as seen, and the read neither consumes
messages as inbound nor applies `allowed_senders` - it is a direct read of the
mailbox, distinct from channel polling. The read is scoped to a recent window
(default the last 10 days) and a bounded message count (default 25), with
size-bounded message bodies, so a large mailbox cannot produce an unbounded
result.

## Access Claims

Configured mail is not the same as authenticated mail.

- Configured means Kopos knows where the mail endpoint is.
- Enabled means the channel or mail service is turned on.
- Authenticated means Kopos has current credential proof.
- Send-capable means SMTP is configured and authenticated.
- Read-capable means IMAP or POP3 is configured and authenticated.

If Kopos cannot prove authentication, it should say so. It should not infer
access from installed skills, memories, or vague tool availability.

## Common Failure Modes

- Proton Bridge is not running.
- The bridge host or port changed.
- The bridge password was not stored in the keystore.
- The account is configured for receive but not send.
- A provider blocks remote plain-text mail, while a local bridge expects a
  plain local socket.

Kopos should surface these as explicit capability or authentication
failures instead of pretending mail access exists.
