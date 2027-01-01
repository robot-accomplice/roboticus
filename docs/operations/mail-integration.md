# Mail integration

Roboticus mail support is runtime-owned and connector-agnostic. Mail receive
and send behavior must flow through the central mail capability/service seam;
channels, dashboard routes, and agency actions consume the resulting capability
facts instead of implementing mail-specific business logic.

## Supported endpoint shapes

- IMAP receive, configured with `channels.email.imap_host` and
  `channels.email.imap_port`.
- POP3 receive, configured with `channels.email.pop3_host` and
  `channels.email.pop3_port`.
- SMTP send, configured with `channels.email.smtp_host`,
  `channels.email.smtp_port`, and `channels.email.from_address`.

Credential proof is separate from endpoint configuration. A configured endpoint
means the runtime knows where to connect. It does not mean Roboticus has proven
authenticated read or send access.

## Runtime ownership

The `internal/mail` runtime service owns SMTP send, IMAP receive, POP3 receive,
threading headers, sender allowlist enforcement, endpoint polling, and
credential-backed protocol authentication. The email channel adapter is a
compatibility transport wrapper: it converts mail service messages into
canonical channel messages and delegates outbound send to the same service.

Do not add IMAP, POP3, SMTP, Proton Bridge, sender allowlist, or mail parsing
logic to dashboard routes, scheduler jobs, agency actions, or channel
connectors. Those surfaces must consume configured-access facts or call the
runtime service seam.

## Proton Bridge

Proton Bridge exposes mail through local IMAP and SMTP services. Roboticus does
not need a Proton-specific runtime path for this case. Configure the bridge as
ordinary local IMAP/SMTP endpoints:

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

Store the bridge password in the Roboticus keystore:

```sh
roboticus keystore set email_password
```

Use the actual host, ports, and bridge credentials shown by Proton Bridge on
the target machine. If the bridge is stopped or credentials are wrong, the
configured-access snapshot must report configured endpoints but unverified
authentication rather than claiming working access.
