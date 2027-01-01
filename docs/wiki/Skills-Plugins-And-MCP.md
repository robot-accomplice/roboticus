# Skills, Plugins, And MCP

Roboticus uses skills, plugins, and MCP servers for different purposes. Treating
them as interchangeable causes confusing setup and false troubleshooting paths.

## Skills

Skills are instruction assets. They help the agent recognize when a capability,
workflow, or domain-specific behavior should apply.

Skills live under the Roboticus skills directory and can be enabled or disabled.
Skill usage counters are diagnostic data; if the dashboard shows zero usage for
every skill, that may indicate missing telemetry rather than proof that no skill
was ever considered.

A skill can also declare a `cli_allowlist` of bare CLI binary names (for example
`cargo`, `rustc`). The `scoped_cli` tool then lets the agent run exactly those
binaries without a full bash grant: it executes them directly with no shell (so
shell metacharacters are inert), accepts only bare executable names (no path, no
whitespace), and runs nothing that is not in an enabled skill's `cli_allowlist`,
failing closed when unconfigured. Its threat surface is a strict subset of the
bash tool, which is why it can be granted where a general shell should not be.

Built-in filesystem tools (`read_file` and `edit_file`) suggest the closest
sibling filenames when a target file does not exist (`ENOENT`), helping the
agent recover from minor filename typos without extra directory scans.

## Plugins

Plugins are executable or packaged extensions. A plugin install must have a
valid manifest in the expected plugin directory. If installation fails with a
message such as "manifest missing", the package layout is wrong or the selected
catalog entry points at the wrong directory.

Web research is a plugin/capability setup concern, not a prompt-only skill
toggle. Installing a skill named like a web capability does not by itself create
browser or search execution support.

Built-in `web_search` is available only when `[web_tools]` points at a real JSON
search API or operator-owned gateway. Google, DuckDuckGo, and similar consumer
search pages should not be treated as normal browser tools because CAPTCHA gates
are expected behavior, not transient failures. If search credentials are
required, configure the gateway URL and token in `roboticus.toml`; if no gateway
is configured, the agent should use direct URL tools for prompt-named sources or
return a clear missing-search-capability blocker.

## MCP Servers

MCP servers expose tools through a standard tool protocol. Roboticus should
discover and route tool use through central runtime/tool-selection paths.

MCP tool availability is not the same thing as permission to perform an action.
The runtime still applies:

- tool selection policy
- channel capability limits
- authority and confirmation rules
- audit and trace recording
- connector boundary rules

### Connecting and authorizing an MCP server

Add a server under `[[mcp.servers]]` in the config (or via the dashboard Settings
MCP catalog). Two authentication paths:

- **Static bearer** - set `auth_token_env` to the name of an environment variable
  holding a bearer token.
- **Turnkey OAuth (v1.3.10+)** - for an OAuth-protected server, run:

  ```sh
  roboticus mcp auth <NAME>
  ```

  This runs the full discovery chain (RFC 9728 protected-resource metadata, RFC 8414
  authorization-server metadata, RFC 7591 dynamic client registration), opens the
  provider's authorize page in your browser, completes the PKCE authorization-code
  exchange on a loopback redirect, and stores the token in the machine keystore. The
  daemon resolves and refreshes that token on startup, so the server connects on the
  next restart with no token to paste. It records the non-secret `oauth`,
  `oauth_client_id`, and `oauth_token_url` fields on the server entry so later
  connects auto-refresh without re-authorizing. Discovery/registration/token calls are
  egress-guarded (they refuse private/reserved/metadata addresses).

Other management: `roboticus mcp list`, `mcp show <NAME>`, `mcp test <NAME>`.

## Catalog Behavior

The catalog is a discovery surface. It should show available registry entries,
installed state, and install failures. If a catalog refresh shows no entries,
check:

- registry reachability
- registry metadata validity
- checksum validation
- daemon logs for typed catalog errors
- whether the dashboard is using the runtime control seam rather than internal
  REST loopback

## Troubleshooting

If installing a plugin from the dashboard appears to do nothing:

- Check the catalog entry and plugin manifest path.
- Try the matching CLI command as a diagnostic fallback.
- Check daemon logs for install errors.
- Verify the daemon and CLI use the same Roboticus home and profile.
- Do not bypass the runtime by calling Roboticus `/api/**` routes from the
  dashboard or a local script.
