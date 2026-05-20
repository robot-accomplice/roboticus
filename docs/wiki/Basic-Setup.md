# Basic Setup

This page is for a first local install. It assumes you want to run Roboticus as
your normal user, not as root.

## Install

Run the installer:

```sh
bash <(curl -fsSL https://roboticus.ai/install.sh)
```

The installer installs the binary and initializes your user workspace layout:

- `~/.roboticus/roboticus.toml`
- `~/.roboticus/skills/`
- `~/.roboticus/plugins/`
- `~/.roboticus/data/`
- `~/.roboticus/workspace/`

If initialization fails, run:

```sh
roboticus init
```

## Configure A Provider

Roboticus needs at least one configured model provider before chat will work.

For Venice:

```sh
roboticus keystore set VENICE_API_KEY
```

Then choose a Venice model in the dashboard or config. If `keystore get` cannot
find a key that was just set, verify that the daemon and CLI are using the same
user account and profile.

Do not run the daemon as root unless you deliberately want root-owned
configuration, root-owned keystore state, and root-owned workspace files.

## Start Roboticus

For foreground testing:

```sh
roboticus serve
```

For a persistent local service, install/start the daemon as your user whenever
the platform supports it. Avoid mixing root and non-root daemon runs against the
same `~/.roboticus` directory.

## Skills, Plugins, And Web Research

Skills and plugins are different things.

- Skills are prompt/tool-selection knowledge stored in `~/.roboticus/skills`.
- Plugins are executable extensions stored in `~/.roboticus/plugins`.
- `web-research` is a plugin, not a skill.
- Built-in `web_search` is not enabled by default unless you configure a real
  search API or operator-owned search gateway.

The dashboard should install plugins through its runtime websocket control
channel, not by calling Roboticus REST APIs internally. If plugin installation
fails, use the CLI as a diagnostic fallback and check the daemon logs for the
typed install error.

## Configure Web Search

Roboticus can read prompt-named URLs with direct web-read tools such as
`http_fetch` or `ghola` when those tools are enabled, but generic public search
requires a configured search API/gateway. Roboticus must not scrape Google,
DuckDuckGo, or similar consumer search-result pages through a normal browser
session.

To enable built-in search, point `[web_tools].web_search_url` at a JSON search
API or gateway and enable the tool:

```toml
[web_tools]
web_search_enabled = true
web_search_url = "https://search.example.com/search"
web_search_api_key = "optional-api-token"
```

If the search gateway requires a bearer token, set `web_search_api_key` to the
token value expected by that gateway. If no search API/gateway is configured,
Roboticus should report that generic public search is unavailable and should
not claim that browser automation can bypass CAPTCHA-gated search pages.

## Troubleshooting

If chat starts but gives no response:

- Check provider funding, provider keys, and selected model availability.
- Check the Observability page for the failed turn.
- Check daemon logs for provider errors, guard failures, database integrity
  warnings, or model timeouts.

If directories are missing:

```sh
roboticus init
roboticus mechanic repair
```

If the dashboard cannot save a control:

- Prefer the CLI until the dashboard control is confirmed migrated to the
  websocket control channel.
- Do not work around this by directly calling `/api/**`; Roboticus REST APIs are
  external integration surfaces, not internal product control paths.
