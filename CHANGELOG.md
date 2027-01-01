# Changelog

All notable changes to Roboticus are documented here.
Format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/).
This project uses [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [2.0.0] - 2027-01-01

### Changed

- **Full `Kopos` to `Roboticus` rebrand:** Renamed Go module (`module roboticus`), CLI binary (`roboticus` / `roboticus.exe`), default config directory and files (`~/.roboticus/roboticus.toml`, `roboticus.db`, `roboticus.pid`, `roboticus.log`, `roboticus.plist`, `roboticus-speech`), environment variable prefix (`ROBOTICUS_*`), macOS Keychain service (`roboticus-keystore-master-key`), dashboard UI, documentation, and Architext data.
- **Unified install, update, and release targets:** Updated `scripts/install.sh`, `scripts/install.ps1`, `cmd/updatecmd`, `scripts/build-voice-runtime.sh`, and `.github/workflows/release.yml` to target `robot-accomplice/roboticus` and `roboticus-*` release assets.
- **CRT robotic eyes:** Unified outer eye rounding and matched tall rounded-rectangle pupil cutout in one horizontal CRT scanline rasterizer with uniform top/bottom scanline thickness, constant quantized pupil width, natural phosphor bloom, and a rasterized non-overlapping thinking ellipsis. Expressive eye emotion presets and continuous camera gaze tracking are inspired by Casey's [cgro00/desk-robot](https://github.com/cgro00/desk-robot) Rocky pack.

### Added

- **An app can declare required settings, and the engine blocks features until they are set (KOP-288).**
  An app manifest adds one `[[settings]]` table per setting with `key` (`[a-z0-9_.]+`, unique),
  `type` (`string`, `int`, `bool` or `secret`), `description` and `feature`. A `default` is
  refused, so no package ships a value. A skill (`requires_feature` in its frontmatter) or a cron
  job (`requires_feature` on create) names a feature. While any setting of that feature is unset,
  the engine does not load the skill and does not run the job (manual run-now returns 409), and it
  logs the feature and every missing key. Both gates fail closed. App code calls
  `configstate.FeatureReady` to get the missing keys. `kopos setup` asks for each unset setting
  (hidden input for secrets, an empty answer skips) and lists the features that stay blocked.
  `kopos config set-app-setting <key> <value>` sets one without a prompt; `--stdin` keeps a secret
  out of shell history. One central function, `configstate.SetAppSetting`, writes every value and
  one `setting_audit` row (migration 102: key, redacted value, actor, source, time) in one
  transaction. No REST route writes these settings. A secret goes to the keystore under
  `app_setting.<key>`; the database holds only a reference, and a locked keystore makes the set
  fail. Migration 103 adds `requires_feature` to cron jobs. `kopos apps install` now keeps
  `manifest.toml` in the profile directory, because the runtime reads the declared settings from
  there. Reinstall an older profile with `--force`, then restart, to pick up its settings.
  A feature that no manifest declares now fails closed: `configstate.FeatureReady` returns
  `ErrUndeclaredFeature`, so a skill or job with a mistyped `requires_feature` (or whose app is
  not installed) does not load or run, cron create over REST and the dashboard rejects it, and
  run-now answers 409. `configstate.AppSettingValue` reads a setting's value for app code (a
  non-secret from `runtime_settings`, a secret through the keystore); a locked or missing
  keystore is an error, never an empty value.

- **Memory rows can carry scopes, and retrieval can filter or boost by scope (KOP-287).** A new
  `memory_scope` table (migration 101) tags a memory row with one or more `kind:id` scopes. The
  engine gives no kind a meaning. Put `memory.WithScopes` on the context of a retrieval call to add
  constraints. A `ScopeFilter` constraint is a hard AND: it removes rows that lack the scope and
  rows with no scope, in every tier and in the FTS, vector and ANN paths. If the scope lookup
  fails, the filter returns nothing. A `ScopeBoost` constraint multiplies the score of a matching
  row by `ScopeBoostMultiplier` (default 1.25) and removes nothing. A call with no constraint is
  unchanged. Memory curation keeps the boundary: it does not merge rows with different scope
  sets, it promotes episodes only inside one scope set and copies that set to the new row, and
  it sweeps orphaned tags. The curation report and the retrieval metrics count scope work.
- **Memory decay, demotion and pruning thresholds are configurable (KOP-286).** The new
  `[memory.retention]` section sets `decay_factor`, `decay_floor`, `cold_days` and `stale_days`.
  The defaults are the old hard-coded values (0.995, 0.1, 90 and 45), so nothing changes without
  config. An `[[memory.retention.override]]` entry sets any of them for one category, so an app
  can keep its decisions from aging out. A days value of `0` disables that rule.

### Security

- **The keystore master key is no longer derived from a file beside the keystore (KOP-424).** On
  macOS the key is 32 random bytes in the login Keychain. `KOPOS_MASTER_KEY` still replaces it and
  is the way to run a daemon with no GUI login (set it in the LaunchAgent environment). On the
  first start after the upgrade, the keystore is re-encrypted under the new key, checked, and only
  then is `machine-id` deleted. **An older binary cannot open a migrated keystore.** Back up
  `keystore.enc` and `machine-id` before you upgrade if you may need to go back. A locked Keychain
  stops the keystore from opening; there is no fallback to `machine-id`. Limit: the key is on the
  `security` command line for one call when it is created. Non-macOS builds keep `machine-id`.
- **Plugin scripts run in an OS sandbox (KOP-423).** Before this change, a plugin script ran
  with no filesystem limits on macOS. `sandbox.enabled` is `false` by default, and on macOS
  that hook did nothing even when it was on. A plugin script is third-party code, so it could
  write anywhere the daemon user can write, including `kopos.toml`, `state.db` and the
  keystore. Now every plugin script runs under the same confinement as `bash`: macOS
  `sandbox-exec`, Linux Landlock. A script can write only beneath its plugin directory, a
  private `TMPDIR`, `skills.workspace_dir` and `sandbox.allowed_paths`. If the confinement
  cannot be applied (for example, on Windows), the script does not run.

  **What you can see after the upgrade:** a plugin script that writes outside those roots
  fails with `Operation not permitted`. Add the directory to `sandbox.allowed_paths`, or set
  `skills.workspace_dir`. To run plugin scripts unconfined, set
  `sandbox.confine_scripts = false`. This key is independent of `sandbox.enabled`.
- **Builds use Go 1.27.5.** Go 1.27.2 has a net/http vulnerability (GO-2026-6859, fixed in
  1.27.4) and a crypto/x509 vulnerability (GO-2026-6809, fixed in 1.27.3) that this code
  reaches. Go 1.27.4 has an encoding/json vulnerability (GO-2026-7038) and a mime/multipart
  vulnerability, both fixed in 1.27.5, that this code also reaches. `govulncheck` fails on
  the earlier versions.
- **`server.api_key` is now enforced (KOP-202).** With a key set, `/api` needs the key in
  `x-api-key` or `Authorization: Bearer`, and `/ws` needs the key or a single-use ticket. The
  dashboard is served to loopback callers only and carries a ticket that expires after 60 seconds.
  After its connection closes, reload the page. The CLI sends the key from `--api-key` or
  `KOPOS_API_KEY`. When a running daemon refuses the CLI, `kopos reset`, `kopos mechanic --repair`
  and `kopos sessions list` stop and do not write the local database. Before this change they treated
  the refusal as "daemon down" and wrote the live database. Limit: any local process can load the
  dashboard and take a ticket, so the key protects against non-loopback callers only.

### Fixed

- **The mail send path now uses `channels.email.smtp_security`.** The runtime did not copy this
  setting, so SMTP always used `auto`. The IMAP and POP3 settings were not affected.

## [1.7.0] - 2026-10-16

### Security

- **Builds use Go 1.27.2.** `go.mod` required Go 1.27.0, which has ten net/http and HTTP/2
  vulnerabilities that this code reaches (GO-2026-6603 to GO-2026-6617, published
  2026-10-08), among them an HTTP/2 server crash and HTTP/2 memory exhaustion. Release builds
  now use 1.27.2, which fixes them.
- **An unset or invalid `security.api_authority` no longer gives the HTTP API Operator
  authority.** The shipped default is Peer, but three fallbacks still said Operator: an empty
  value, a value the config loader healed (for example the `"None"` that an older dashboard
  offered), and the value `kopos mechanic` proposed as its repair. All three now use the shipped
  default, and so do `allowlist_authority` and `trusted_authority`. A value you set explicitly
  is unchanged. Model exercises now run at the authority of the surface that starts them: the
  CLI and the dashboard's control channel run as the operator, and the HTTP route runs at
  `security.api_authority`.
- **The HTTP API now runs at Peer by default, not Operator.** The HTTP API cannot say who is calling
  (`server.api_key` is not enforced, see Known gaps), so its default no longer grants the authority
  that reaches `bash`, `config_set` and wallet tools. The CLI, the TUI and the dashboard's control
  channel are control surfaces and keep Operator. **An install that saved its config under v1.6.0
  holds `api_authority = "Operator"` explicitly, because a config save writes every field, and an
  explicit value is kept on upgrade.** Check `security.api_authority` in your `kopos.toml`; set it to
  `"Peer"` to take the new default.
- **The plaintext-wallet migration destroyed the private key it claimed to encrypt. If you
  ran v1.6.0 or earlier with a legacy plaintext `wallet.json`, CHECK YOUR WALLET ADDRESS
  NOW.** `MigratePlaintextWallet` encrypted the wallet file's JSON bytes instead of the
  32-byte private key, then overwrote the only copy with no backup and logged "wallet
  encrypted successfully; plaintext key removed from disk". The load path accepted the
  result with no length check, so the daemon came up with a valid-looking wallet at a
  DIFFERENT, unfunded address and polled balances for it. The migration runs unattended at
  daemon start. Introduced 2026-04-06 in `1cffb9d9` and shipped in v1.6.0; it had no test
  coverage until this release.

  Run `kopos wallet show` and compare the address against the one you funded. If they
  differ, the key for the funded address was overwritten and cannot be recovered from the
  file -- restore it from your own backup or seed. Fixed in `90d9deb4`: the migration
  encrypts the key, PROVES the encrypted form decrypts back to the same address before
  touching the plaintext, aborts with the plaintext intact if it does not, and writes
  atomically. `fromBytes` now refuses anything that is not a valid 32-byte scalar, so a
  non-key payload can never again become a plausible wallet.

- **The agent's `bash` tool is now confined, and it can delete files only in its workspace.**
  Before this release, `bash` checked only its `cwd` argument. The command text could name any
  path, and no OS sandbox applied to it. Cron turns run with self-generated authority, which
  allows `bash`. In release soaks, a model-written cleanup command deleted every file in the
  agent's own instance home (config, keystore, `state.db`), and another ran
  `rm -rf /tmp/* /var/tmp/*` on the host.

  Every `bash` command can now write only beneath the agent workspace, the file-tool allowed
  paths, and `sandbox.allowed_paths`. `TMPDIR` points to `<workspace>/.tmp`. The shared `/tmp`
  is not writable. On macOS the confinement uses `sandbox-exec`; on Linux it uses Landlock.
  If the confinement cannot be applied (for example, a Linux kernel without Landlock, or
  Windows), `bash` refuses the command and does not run it.

  **What you can see after the upgrade:** a `bash` command that writes outside those roots
  fails with `Operation not permitted`. Build tools that write a cache in your home directory
  are one example. Add the cache directory to `sandbox.allowed_paths`. On macOS, `mktemp` with
  no template ignores `TMPDIR` and fails; use `mktemp "$TMPDIR/name.XXXXXX"`. To run `bash`
  unconfined, set `sandbox.confine_bash = false`. This key is independent of
  `sandbox.enabled`.

- **A cron job can no longer run with more authority than the caller who created it.** Before
  this release, every cron run had self-generated authority, which allows `bash`,
  `config_set` and `browser_evaluate`. A Peer caller could create or rewrite a cron job and
  get those tools when the job ran. Peer callers include the HTTP API at its default
  `security.api_authority`, every allowlisted channel member, and any email sender. The cron
  routes, the agent's `cron` tool and the scheduler shortcut all accepted a Peer.

  Each job now stores the authority of whoever created it (migration 100). A run is capped at
  the lower of self-generated and that stored authority. Any change to a job lowers the stored
  authority to the authority of the caller who made the change. An operator who rewrites a Peer
  job does not raise it.

  **What you can see after the upgrade:** jobs that existed before the upgrade keep
  self-generated authority. A new job created over the HTTP API, or by a Peer in a channel, can
  no longer use `bash` or other dangerous tools when it runs. Create such a job from the
  dashboard, which acts as the operator. The cron logs now show
  `creator_authority` when a job is created or changed, and `run_authority` when it runs.

### Upgrading from Roboticus

- **A keystore written before the rename is migrated automatically on first open.** The
  machine-derived passphrase is a literal string containing the product name
  (`kopos-machine-key:` + machine-id), so renaming the product renamed the key that opens
  every keystore already on disk. `machine-id` and `keystore.enc` were both untouched; the
  derivation moved. Kopos now retries the pre-rename derivation, re-encrypts under the
  current one, and proves the result decrypts back with the same secret count before
  accepting it, restoring the original file if it does not. It runs once per keystore.
  Before it rewrites anything it keeps the original, byte for byte, at
  `keystore.enc.pre-rename` (mode 0600) beside the keystore; if that backup cannot be written,
  the keystore is not rewritten, still opens for that run, and the migration is tried again at
  the next start. The boot screen says what the migration did and where the backup is. Delete
  the backup once you have confirmed your keys work.

  **The symptom, if you hit this before upgrading, does not look like a keystore problem.**
  A keystore that will not open resolves no API key, so requests go out unauthenticated and
  the provider answers 401: you see `unauthorized: provider <name>: Authentication Fails`
  against a key that is perfectly valid. If you have been chasing a provider credential
  since upgrading, this is probably why.

  The migration is skipped when `KOPOS_MASTER_KEY` is set, because an operator who names a
  key must get that key or a loud failure. To do it by hand instead:
  `export KOPOS_MASTER_KEY="roboticus-machine-key:$(cat <instance-dir>/machine-id)"` and run
  `kopos keystore rekey` with `KOPOS_NEW_MASTER_KEY` set to the `kopos-machine-key:` form.

### Licence and project relocation

**Roboticus is no longer distributed under Apache-2.0.** As of this release the licence is
proprietary: copyright Outrider Labs, all rights reserved, with no right to use, copy, modify
or distribute the software except under a separate written agreement. The project has moved to
`https://github.com/Outrider-Labs/kopos-engine` and its repositories are private.

If you obtained an earlier version under Apache-2.0, the terms that applied to that version are
unchanged by this notice; it governs this release onward. Third-party dependencies and any model
weights you obtain separately keep their own licences, which this change does not affect.

The update and app-install paths call the unauthenticated GitHub API and therefore return 404
against the now-private repositories. A distribution channel has not yet been settled, so those
paths are non-functional in this release rather than silently repointed.

Realtime conversation ingestion: the agent listens continuously, transcribes on-device by default,
answers while you are still speaking, and sees through a camera on request. Every path is off by
default, and the always-on microphone resolves to the least authority the system has with a ceiling
it cannot raise, by construction rather than convention.

### Added
- Always-on listen loop with voice-activity detection and wake-phrase turn start; `[listen]`
  configuration section, documented for operators in the wiki and `docs/configuration.md`.
- Barge-in: a new utterance cancels the turn in flight, token-scoped so a stale caller cannot
  cancel a turn that has since been replaced. Each interruption writes a `turn_interruptions`
  record naming what committed before the cancel landed (migration 097).
- Camera capture on request, consent-gated by default.
- Per-turn framework-latency attribution, and a release gate that asserts on the latency this
  framework is responsible for rather than on wall clock.

### Fixed
- Asking for "files whose names contain roadmap" now finds them. The file-search tool's own text told
  the agent to search by extension only, so the bundled local model searched every markdown file
  instead (in replay, 0 of 10 searched by name). The text now shows both forms, by extension and by
  part of the name; in replay, 10 of 10 searched by name.
- When the agent's reply to a correction ("continue in one sentence and name one file you observed")
  broke the one-sentence form, the framework replaced the whole reply with its own sentence ("I
  observed `X` in docs/testing."). On the bundled local model, which gets no second try, that
  happened to every such reply. You now receive the agent's own reply, and the broken form is
  recorded in the turn's diagnostics.
- A one-sentence reply that contains a relative path (for example `../docs/testing/x.md`) is no
  longer rejected as several sentences. The check counted each dot of the path as a sentence end.
- In a long session, what the agent found with a file search or a directory listing now stays
  available after that part of the conversation scrolls out of its context. The record of work
  already done used to say only "searched the docs folder: done". It now says what was searched for
  and what was found, as a short list of names, for example "pattern **/*roadmap*: found 2:
  roadmap.json, v1.0.7-roadmap.md". This applies only to file searches and directory listings; the
  output of other tools, which can hold file contents or credentials, is still left out. When you
  ask to return to an earlier topic, those findings are also given to the agent right after your
  question, where the bundled 3B uses them: on the recorded failing request, answers that named the
  files found went from 0 of 6 to 6 of 6.
- The agent now answers questions about its own behaviour from its own documentation even when the
  question does not name Kopos. Example: "what default quality threshold should count as pass for
  benchmark rows?" (the documented answer is 0.50). Before, the documentation was reachable only
  through a search tool that a small local model did not use for such a question, so the answer was
  a guess. Now, when one documentation passage is close enough in meaning to your question, it is
  given to the model with its source. The bar is set high on purpose: across every soak prompt and
  adversarial probe, only questions that the documentation answers directly clear it. Each decision
  is recorded in the turn's diagnostics with its score.
- When you ask for a specific form of reply ("one short sentence that includes the phrase X",
  "answer with only READY", "return only the number"), the agent now receives that requirement again
  right after your message, in the same words the output check enforces. On the bundled 3B the reply
  had drifted ("okay" for "ok", paraphrases) since the context order changed earlier in this
  release; with the restatement the recorded failing request went from 3 of 10 to 10 of 10. A
  required phrase that appears only inside text you quote (for example a customer comment you ask
  the agent to summarize) is no longer treated as your requirement.
- When you ask for one word as the whole reply ("answer with only READY") and the agent gives exactly
  that word, the reply now stands. The check that decides whether a draft answers your request could
  reject it while reasoning about an earlier question, and the agent then drifted away from the word
  you asked for. The output check and the answer check now share one rule for what counts as that
  word. A reply that adds anything to the word is still checked as before.
- In a long session, the names you give things now survive. The history digest that shortens older
  turns treated your own messages as filler and kept only their first few words ("Narrow it again to
  what happens after a user interrupts a topic with a tool request." became "Narrow it again to"),
  or dropped them at a tight budget; it now keeps your messages verbatim. And when a turn refers back
  ("return to the original topic", "what did we narrow it to") or uses a name you gave earlier
  ("call that concern continuity-under-interruption", "'target docs dir' means ..."), the agent now
  receives those names in your own words right after your question. On the bundled 3B, 24 turns into
  a session, the right answer went from 0 of 28 replays to 5 of 6.
- A question that discussed agent behaviour, such as "what happens after a user interrupts a topic
  with a tool request", could be classified as a scheduling task. The turn then had to prove it used
  the scheduler, which no answer to a discussion can do, so it looped until its budget ran out. A turn
  now counts as a scheduling turn only if it is nearer the scheduler examples than both the live-web
  and the self-contained examples, by a threshold measured on the bundled embedder. The turn
  classifier's calibration soaks now run on that embedder in the embedder gate; before, they looked
  for Ollama and skipped.
- On a local model whose chat template accepts a trailing system message (the bundled 3B), the
  turn's retrieved memory and runtime grounding were placed after the user's message, so the model
  read them after the instruction and ignored short literal instructions ("answer with only READY":
  1 of 16 correct, 16 of 16 with the instruction last). Both now go before the current user message;
  the instruction's restated contract still follows it.
- A reply-only literal answer ("answer with only READY") could ship with a verifier note appended,
  which broke the format the user asked for. A note about how the answer reads is no longer appended
  to an exact literal; a doubt about whether it is true still is.
- An artifact write whose path re-rooted the destination the user named (`/tmp/notes/a.md` for
  `notes/a.md`) was refused by policy instead of written. It is now repaired to the user's
  destination, and policy still checks the result.
- During shutdown the channel pollers kept receiving for up to 5 seconds while the background worker
  was draining, and the worker dropped those messages with a debug-level log. Pollers now stop
  receiving once shutdown begins (an unreceived message is delivered on the next start), and a
  dropped task is logged as a warning.
- `models rescore` read a turn whose record retention had deleted as a turn that called no tools,
  and regraded good tool-use rows down in place. Such rows now keep their original grade and are
  counted as kept.
- `service_requests`, the only record that a customer paid, was deleted at 30 days by an
  unattended sweep. Moved to the financial retention class with its own boundary guard.
- Waited-on time (tool execution, operator approval) was billed to the framework in turn
  diagnostics, and the latency verdict printed `model-bound` regardless of what it measured.
- The mail poller pinned the background worker's WaitGroup, so every graceful shutdown burned the
  full drain timeout and logged a data-loss warning that meant nothing.
- Four directory-prune lists disagreed across four walkers; one shared set, two tiers. A project
  file count over a large tree went from 23.7s to under a second.
- Inspection-target shaping contradicted itself: two code paths told the model to ask the user
  before inspecting anything while three told it to inspect first and never claim inability
  without a failed tool call. One owner now; ambiguity instructs a search.
- Recursive globs no longer descend into machine-generated trees.
- A turn that had already produced a correct answer could ship a non-answer instead. When the answer
  judge runs on the same model that wrote the draft, its verdict is not independent evidence, and
  three paths acted on it as though it were: an unusable tool result blocked the retained draft, the
  churn exit discarded the draft before anything could commit it, and the retry loop re-judged the
  model's own re-wording until the turn ran out of room. A self-adjudicating judge now gets one
  recovery pass, and the turn's candidate answer is retained where the verdict is computed, upstream
  of every exit. A judge routed to a different model keeps full authority to reject and to retry.
- Raw tool-failure text could be delivered as the answer. Synthesis joined failed calls into prose
  ("no files matched ... Error: invalid glob pattern") on the path that outranks the model's own
  draft, because the filters judged how the output read and an error string reads as text. Synthesis
  now reads the executor's own failure verdict instead.
- The "couldn't extract readable content" notice claimed the agent had reached sources, on turns
  that touched no source at all. It now states only what that path establishes: tools ran and
  returned nothing usable.
- The diagnostic recorded when a draft answer is rejected said the draft "was not committed" and was
  "discarded", including on the paths that ship that same draft as the turn's answer. Anyone
  reconstructing a turn from the recorded trail was told the opposite of what happened. What was
  done with the draft is now a closed set of outcomes, each with its own account, so the sentence
  and the field beside it cannot disagree.
- The catalog floor claimed a 4GB minimum for weights that need 8GB, a number inherited from the
  smaller model it replaced. Every other tier in the catalog reserves about three times a model's
  resident footprint; this one reserved 1.78 times, which on a 4GB machine is no headroom at all.
  A test now holds every tier to the reserve the catalog was built on.

### Changed
- The file-size ratchet freezes a ceiling per file instead of counting the files over the cap. As a
  count it allowed `internal/agent/loop.go` to grow from 549 to 561 lines unnoticed, in a change
  that split two sibling files for that same cap. That file is now 477 lines, and #464 is closed.
- The chat-model catalog floor is a 3B. The 1.5B it replaces was measured unfit for this product's
  work in five independent places, and was reachable three ways: config repair healed a stale
  bundled-local pin onto it, the provisioner installed it as the bootstrap, and it was the
  always-fits fallback on a machine nothing larger fits. This project distributes no weights, only a
  catalog, digest pins and a provisioner; configuration and model selection remain yours to set, and
  an explicit pin is unaffected.

### Known gaps
- `server.api_key` is accepted and NOT enforced; the daemon warns at boot. Enforcing it today would
  lock the operator out of the dashboard, so the complete change ships in v1.7.1 (#450).
- Turn diagnostics do not reconcile, so unrecorded work is indistinguishable from framework time
  (#458, v1.7.1).
- Model IDs are Go literals and model capability is inferred from name substrings, so a model outside
  the known list silently receives a wrong context budget and tier (#465).
- Semantic tool selection can put the cron tool on the surface for a greeting, which three
  classifiers then disagree about. The answerability defect that caused is fixed; the disagreement
  is not (#466).
- The release soak suite cannot resume, and its scorecard records no git commit, so a gate artifact
  cannot name the code it gated (#467).

## [1.6.0] - 2026-07-21

Complex, web-interactive workflow execution: a local-first agent that drives a real Chrome browser
over CDP to read, navigate, and actuate on live third-party sites (fill and submit forms), with a
code-enforced safety posture (shadow-by-default) and a durable, root-causable audit trail. Shipped
after a five-round ABORT premortem converged from 8 blockers to a clean GO, every finding reproduced
from source and closed with a regression test. The release-defining functional gate (a real
the filing site filing) was executed live and reached the full path with every fix working in production,
but did not complete a verified filing within the turn budget (a model/workflow-length limit, not a
framework defect); the operator waived the gate for ship (recorded in Release Truth).

### Added
- Native web-actuation tool surface over CDP: `browser_navigate`, `browser_read_page`,
  `browser_read_text`, `browser_screenshot`, `browser_click`, `browser_type`, `browser_set_file_input`,
  `browser_evaluate`, plus tab awareness (`browser_tabs`, `browser_switch_tab`, `browser_close_tab`).
- Tab following: a click that opens a new tab (Easy-apply flows, OAuth popups) is followed and adopted.
- Trusted-click actuation (CDP mouse dispatch, not `el.click()`), with covered-element hit-testing that
  refuses a click landing on an overlay (cookie banner, modal) instead of the target.
- Durable actuation audit trail: each click records the resolved element descriptor, label,
  coordinates, and post-click URL into the tool ledger; actuation-receipt screenshots with
  operator-configurable retention (`browser.receipt_retention_max_count`).
- CDP event handling: JavaScript dialogs (alert/beforeunload accepted; confirm/prompt dismissed),
  refused downloads, and popups are surfaced as notices rather than silently swallowed.
- Kimi (moonshot.ai) provider preset.
- Operator-configurable injection ceiling: `security.threat_caution_ceiling` is now read at runtime.

### Changed
- Read-first navigation contract: `browser_navigate` refuses a URL the agent has not observed on a
  page it read (configurable via `browser.require_observed_navigation`).
- `browser.mode` is a code-enforced actuation posture - `shadow` (plan-only, the default and the hard
  guarantee), or `autonomous`; an unset/typo'd/`assisted` value fail-closes to shadow with a loud
  startup warning.
- Superseded `browser_read_page` results are compacted (dead refs always reclaimed; page text kept on
  large-context models, dropped under small-context pressure) to protect the turn budget.
- Exercise-grading rewrite: TOOL_USE grounds on the tool-call ledger, failures are classified by cause,
  and stale-regime baseline priors are refused at every read site.

### Fixed
- Injection defense on tool output now caps authority on the caution band (not only block), decodes
  HTML/percent entities, and redacts a detected injection from the recorded output so it cannot persist
  cross-turn; applied on both the success and error paths.
- Answer fidelity: the v1.3.9 over-fire guard is preserved on web turns (a substantive answer is never
  force-routed through the constrained decoder).
- No auto-replay of an approval-gated actuation on socket recovery; a delivered-but-unconfirmed
  actuation is reported and recorded as `unconfirmed`, never `failed` or `success`.
- Grounded-actuation shaping preserves sibling tool calls; a possibly-landed submit records its audit.
- HTTP `/api/browser` gates every state-changing action (actuation, navigation, tab management, history)
  and browser start/stop for an unauthenticated-loopback caller.

## [1.5.1] - 2026-07-10

v1.5.0 stability aftercare. A patch release that hardens the v1.5.0 rollout: it fixes the macOS
bundled-sidecar outage (an extracted llama.cpp runtime whose code signature macOS rejected at exec,
SIGKILLing both sidecars) and makes the daemon self-heal it before spawn; corrects a cluster of
mechanic defects observed live in production (hygiene classification hammering a paid cloud provider,
a quarantined plugin re-registering and failing on every heartbeat, multi-GB stale backups never
reclaimed); fixes a source/dev build that reported itself up to date instead of upgrading to a
release; makes the maintenance heartbeat single-flight; and lands a full README accuracy audit. No
new user-facing capability beyond the mechanic disk-reclaim domain. Gated by `go test -race`, an
ABORT premortem on the frozen HEAD (GO, `docs/releases/v1.5.1-abort.md`), and the full behavioral
soak suite (10/10 green).

### Added

- **Mechanic disk-reclaim domain:** a propose-only maintenance domain that reclaims over-retained
  safety/undo artifacts under the instance dir - redundant verified DB snapshots, corruption
  forensics, recovery snapshots, unpruned config-file backups, and orphaned model weights - each by
  structural signature match with a newest-N retention floor and live-file exclusion. Surfaced on the
  maintenance heartbeat (report-only) and applied only through an explicit operator confirm via
  `roboticus mechanic`, matching the workspace/plugins-skills domains. Addresses multi-GB backup
  accumulation that the mechanic previously never cleaned.

### Fixed

- **macOS bundled-sidecar SIGKILL (v1.5.0 prod outage):** the update/runtime-install path did not
  ad-hoc code-sign the extracted llama.cpp binaries+dylibs on macOS, so AMFI/taskgated rejected the
  runtime-invalid signature and SIGKILLed llama-server at exec (both the embedder :11435 and chat
  host :11436), silently degrading to the n-gram embedder floor and a connection-refused chat route.
  Install-time now ad-hoc-signs the runtime, and the daemon **self-heals** it once per lifetime
  before spawning either sidecar (unconditional re-sign, since `codesign --verify` passes on disk
  even while the kernel rejects the signature at exec).
- **Mechanic hygiene routed to a paid cloud provider:** the workspace grounding-judge classified
  ambiguous files by escalating to OpenRouter on every maintenance heartbeat (an inverted route gate)
  and timed out noisily. It is now pinned to the local route with `NoEscalate` (cloud impossible by
  construction) and runs only when that route is healthy, degrading to mechanical-only otherwise; the
  caller is tagged (Rule 14) so a failure is attributable without a goroutine-stack dump.
- **Quarantined plugin re-registered every heartbeat:** the plugin registry scan walked recursively
  into the mechanic quarantine subtree and re-registered a dead plugin, failing (and log-spamming) on
  every scan. `ScanDirectory` now skips the quarantine subtree via a single shared constant so the
  scanner and the quarantiner agree on the path.
- **Source/dev build reported up to date instead of upgrading:** version comparison ranked a
  non-numeric `dev-<sha>` base above a real release (lexical `d > 1`), so a source build never
  upgraded. A non-numeric base now sorts older than any release.
- **Maintenance heartbeat could stack overlapping passes:** an over-running heartbeat re-fired
  back-to-back on the buffered ticker tick. The loop now drains the pending tick after each pass
  (single-flight), resuming at the next interval; a no-op on the happy path.
- **Disk-reclaim telemetry over-counted freed bytes** on a partial-apply failure, and the apply
  confirm prompt hard-coded a stale per-domain reversal list. Both corrected (count reflects work
  actually done; the prompt is domain-agnostic).
- **README accuracy:** a full line-by-line audit reconciled the banner, badges, and counts with the
  source of truth (channels 8, migrations 73, fuzz targets 10, bundled providers 20, test-file
  count), and removed an invocation of the non-existent `parity-audit` command (also excised from the
  developer docs).

### Changed

- The scheduler lease-renewal test is now deterministic (event-synchronized rather than
  wall-clock-bound), eliminating a slow-CI-runner timing flake.

## [1.5.0] - 2026-07-09

Consolidated release. Its core is a foundation-RCA remediation pass; on top of that it lands the
first alternative model-catalog source (**Hugging Bay**, the feature that makes this a minor bump),
a batch of evidence-recovery and verifier-coverage correctness fixes, a systemic CLI-output
formatting fix, two CI-reliability fixes, and a crypto dependency bump. The foundation-RCA core:
everything in it traces to a single root-cause pass
(`docs/releases/foundation-rca.md`) that collapsed a cluster of fidelity, recall, and
local-primary symptoms into four common causes, each fixed here: **CC-1** - the control and
diagnostic plane was calibrated for cloud, so the circuit breaker was net-harmful on a sole-local
route and correct answers were being stamped `degraded`; **CC-2** - the prompt scaffold was untyped
text on the generation surface, causing the internal monologue to leak, operator/agent pronouns to
scramble, and verifier repairs to be wasted; **CC-3** - an `active` memory was not actually
recallable (its derived FTS/embedding index was gutted on decay, leaving ~75% of active memory dark
and producing false "no memory" denials); and **CC-4** - non-primary and background paths ran
context-free and drifted to cloud (the recorded 47,541 `gpt-4o-mini` distillation calls). Gated by
`go test -race`, an ABORT premortem on the frozen HEAD, and the full behavioral soak.

### Added

- **Hugging Bay as a selectable model-catalog source:** `roboticus models catalog {search,files,install}`
  and the dashboard Catalog controls can now discover and install GGUF chat models from
  [Hugging Bay](https://huggingbay.xyz) as well as HuggingFace, selected with `--source huggingbay`
  (CLI) or the `source` control param (dashboard). A new `internal/catalog.Source` interface fronts
  both registries; `GGUFSpec` gains an optional `url` so a source that hosts files by a self-contained
  URL (rather than a repo/revision/file triple) can be installed and re-provisioned on restart. The
  SHA-256 pin remains the single trust boundary: downloaded bytes are fail-closed verified against the
  resolved hash regardless of origin, so an alternative source's hosted bytes are untrusted and the
  content hash is the control (identical guarantee to the HuggingFace path).
- **Recall index-health coverage gauge:** `RunHygiene` records, after the reactivation FTS rebuild,
  the active-memory total and how many active rows are still missing their FTS row
  (`HygieneReport.ActiveMemoryTotal` / `ActiveMemoryMissingFTSAfter`, via a `db.MemoryIndexHealth`
  probe). Post-repair the deficit should be `0`; a non-zero value is the red flag that recall did
  not fully heal, surfaced in the mechanic hygiene report. Best-effort - a probe error never fails
  the hygiene run.
- **Config-driven embedding backfill batch:** the embedding backfill's hardcoded `LIMIT 25` becomes
  `memory.embedding_backfill_batch` (`0` = built-in default 25), so a large dark corpus can be
  healed faster or a slow local embedder eased, without a binary change.

### Changed

- **Semantic subgoal typing replaces the pronoun-scramble denylist (CC-2):** derived subgoals are
  typed via the embedding intent classifier, and only genuine task subgoals flow into executive-state
  population and the verifier coverage contract; conversational (identity/chat/ack/roleplay)
  fragments are excluded. This retires the brittle, language-specific `dropConversationalIdentityGoals`
  phrase denylist - no phrase or word matching. The shared classifier exemplars are untouched.
- **Background and off-pipeline callers are pinned to the local maintenance route (CC-4):** the
  distillation heartbeat, `turn_analysis`, and the session-less `sessions_analyze` diagnostic now
  request `Service.MaintenanceModel()` with `AgentRole=subagent` instead of re-deciding the route
  per call. The LLM reranker resolves an empty model to `Models.Primary` at both assembly seams
  (mirroring the already-safe workspace judge). Under the current local-only prod config this is
  structural regression-proofing; it keeps these callers local even if a cloud fallback is later
  added. The onboarding interview is intentionally left un-pinned pending an operator product call.
- **Render-2 reflect/continuation overlay is compacted:** the trailing reflect/continuation overlay
  no longer restates TASK, AUTHORITATIVE OBSERVED RESULTS, and KEY TOOL OUTCOMES, because the full
  conversation history is already sent above the overlay; `TOTOF.RenderOverlay` /
  `ContinuationArtifact.RenderOverlay` emit only open issues plus the finalization/continuation
  instruction, cutting a re-prefill worth roughly 37% of local prefill on those inferences.
- **Go toolchain bumped to 1.26.5** (the `go` directive in `go.mod`, which CI reads), patching the
  reachable `crypto/tls` stdlib vulnerability GO-2026-5856.
- **`golang.org/x/crypto` bumped 0.49.0 → 0.52.0** (dependabot security update).
- **The onboarding interview may use the best available model (R2 decision):** resolving the product
  call noted above, the first-run interview is allowed to route to the strongest model rather than the
  pinned local maintenance route, so onboarding quality is not floor-bound.

### Fixed

- **Circuit breaker is no longer net-harmful on a sole-local route (CC-1):** a breaker exists to fail
  over, so a sole-local route (`fallbacks=[]`) with nowhere to fail over must not block the only
  model once its breaker opens - that converted a transient or slow local into a total outage.
  `breakerSkipError` now bypasses an ordinary open state for a sole-local route, a successful bypassed
  serve heals the stale trip, and credit-exhaustion (402) plus operator force-open still block.
  `fallback_count` no longer reports a phantom `fallbacks=1` on a sole-candidate turn (it is gated on
  a real remaining candidate).
- **A turn that answered is no longer stamped `degraded` (CC-1, F-A3):** the toolless-stall override
  fired on `RequestTools>0 && ToolCallCount==0` plus a liveness warning, with no check that the turn
  actually failed to answer, so a slow local model answering directly from recall or world-knowledge
  was mislabeled `degraded` and poisoned the quality tracker. The silent-failure signal now also
  requires that no non-empty answer was finalized; the true stall (offered tools, ran none, empty
  answer, stalled) still degrades.
- **Leaked scaffold is stripped by provenance (CC-2):** a weak model echoing the injected
  memory/executive scaffold (`[Memory Index]` / `[Active Memory]` / `[Working State]` / TOTOF) as its
  answer is now caught by matching the answer against the actual scaffold strings injected this turn,
  not by re-recognizing a rendered prefix - so a reshaped or repositioned echo no longer leaks. A
  majority-scaffold answer becomes a non-answer recovery; a stray leaked line is stripped with authored
  prose preserved. The echoable empty-index fallback string is dropped so the model cannot parrot it.
- **Reactivated memory is rebuilt into recall - heals 75% dark memory (CC-3):** decay-hygiene deletes
  a memory's `memory_fts` rows on inactivation, but the reactivation paths healed only base
  `memory_state`, so reactivated memories stayed dark to recall and rendered false "no memory"
  denials (measured on prod: 584/779, 75%, of active semantic memories were missing from
  `memory_fts`). A `repairReactivatedMemoryDerivedRows` pass - the exact inverse of the inactivation
  delete, idempotent and byte-identical to trigger-built rows - runs each hygiene cycle, and
  **migration 085** one-time-heals the existing dark backlog.
- **A gutted index no longer produces a confident false denial (CC-3):** `AssembleContext`
  reclassifies a `no_evidence` gap as `MemoryGapIndexDegraded` when the active corpus has dark FTS
  rows, rendering a non-denying, `recall_memory`-pointing notice instead of asserting absence; the
  verifier treats that state as not-proof-of-absence, so a non-derivable prompt must hedge while a
  recall-free prompt (arithmetic/time) stays unconstrained. The wasted working/ambient pre-render is
  reordered to a fallback that runs only when retrieval did not populate context (one assembly per
  turn instead of two).
- **World-knowledge subgoals skip the wasted verifier repair (CC-2 latency):** a covered factual
  subgoal fired `unsupported_subgoal` and triggered a second full-prefill verifier repair, because
  the evidence-optional gate never covered world-knowledge facts. A task subgoal the embedding
  classifier confidently places in `IntentQuestion` is marked `WorldKnowledge` and treated as
  evidence-optional, but only after every existing evidence-requiring guard still runs (entity-support,
  freshness, policy, action-plan, tool/artifact proofs), so it is non-regressing by construction.
- **Pronoun scramble at the executive-state seam:** identity questions were being recorded as the
  agent's own verified subgoals, scrambling operator-vs-agent pronouns; they are filtered at the
  `BuildVerificationContext` convergence point across both the decomposition/task-synthesis path and
  the user-prompt fallback (superseded by the CC-2 semantic typing above, landed first as the
  foundation fix).
- **Flaky `-race internal/db` writer-gate FAIL:** the writer-gate completion backstops were tight
  wall-clock bounds (200ms–1s) on ops that finish in under 1ms, so a correct gate tripped them under
  pathological runner slowness. They now route through one deadlock-scale constant
  (`gateDeadlockGuard = 30s`) - only a true hang trips it; the tight fairness/ordering assertions that
  slowness cannot break are kept.
- **Evidence-recovery augments the model's answer instead of replacing it (issue #173):** the
  post-success verifier retry was discarding a correct model answer and substituting recovered
  evidence; it now augments, never replaces, so a right answer survives the recovery path. Evidence
  projection also skips all memory-introspection (not only the empty-recall case), keeping the
  projected evidence clean.
- **Verifier subgoal-coverage excludes non-content directives (issue #172):** framework/scaffold
  directive fragments were counted as uncovered subgoals, firing spurious coverage failures; they are
  filtered before the coverage contract is evaluated.
- **CLI / mechanic output honors the house formatting rules:** user-facing output had em dashes
  (against the no-em-dash rule) and the mechanic proposal/status block did not wrap or column-align;
  the block now wraps within its column, aligns the status column, and uses text-presentation warn/gear
  glyphs so Windows Terminal does not eat the trailing space. An AST guard test fails the build on any
  em dash in a user-facing string literal.
- **CI fuzz + config-watcher flakes eliminated at root:** the Soak + Extended Fuzz job routed through
  the deterministic `ci-fuzz.sh` guard so the Go fuzzing coordinator's benign "context deadline
  exceeded" shutdown race under runner contention no longer fails the build (real crashers still fail),
  and `ConfigWatcher` detects changes by content hash instead of mtime so two writes sharing a coarse
  mtime tick (a Windows flake, and a latent same-tick-edit correctness bug) are no longer missed.

### Instrumentation

- Session-less router selections are now audited (Rule 14): `recordModelSelectionFromRequest`
  previously early-returned when turn/session were absent, so every background selection was
  unrecorded (prod: 209 events, 0 with a background turn id). It now substitutes unique sentinels
  (`turn_id = "bg-"+db.NewID()`, `session = "background"`, a `-background` strategy suffix) so a
  context-free router decision is auditable and background events are not collapsed into one row by
  the upsert. Recall index-health (`db.MemoryIndexHealth`) surfaces active-vs-indexed coverage in the
  hygiene report.

## [1.4.3] - 2026-07-08

Local-primary readiness release. Makes a capable LOCAL model a viable working primary: the bundled
chat host's tool-calling no longer depends on each model emitting well-formed calls, local-primary
latency drops via llama.cpp KV-cache prefix reuse, and setup now picks the local model by measured
throughput, not RAM alone. Promotes the LittleLamb constrained tool-caller to the default
tool-decision path, with a hard guarantee that a correct drafted answer is preserved, never
discarded. Gated by `go test -race`, a five-station ABORT premortem on the frozen HEAD, and the full
behavioral soak including a new LittleLamb repeat-back gate.

### Added

- **LittleLamb default-on deterministic tool-caller:** when the bundled chat host is enabled, a
  no-native-tool-call turn now asks the sidecar's grammar-constrained decision whether to force a
  valid on-surface tool call or keep the model's direct answer, so local tool-calling no longer
  depends on each model emitting well-formed calls. Augment-not-replace: a correct drafted answer is
  preserved alongside any forced call, and every routing decision (router input, choice, and
  fail-open error) is recorded in turn diagnostics for RCA.
- **Speed-aware local model auto-pick:** setup and install choose the local chat model by measured
  backend throughput, not RAM alone. A discrete NVIDIA/AMD GPU gets the larger tier; an
  Apple/integrated (Metal/Vulkan) or CPU backend is capped to a model it can actually run at
  interactive speed, so a machine is never handed a model that fits memory but crawls. Adds
  Qwen2.5-3B as an eval candidate (the measured sweet spot for integrated GPUs).

### Fixed

- **Local-primary latency:** dynamic grounding (local time, proof obligations) is emitted after
  conversation history, so the static prefix and the growing history reuse the llama.cpp KV cache
  across a turn's ReAct inferences and across turns; only the volatile tail re-prefills. The bundled
  chat endpoint is exempted from the 60s fast-endpoint timeout so a legitimately long local
  inference is not cut off mid-generation. A no-progress route now advances to a fallback route
  before terminating instead of churning in place.
- **Durable memory reactivation:** a one-time heal re-activates durable memory that decay wrongly
  pruned (follow-through on the v1.4.2 recall fix), touching only decay-pruned entries and never
  those superseded, deduplicated, or derivable.

### Instrumentation

- Per-attempt local KV-cache reuse, per-turn inference timing (migration 084), toolless-stall
  silent-failure detection, and full LittleLamb routing telemetry recorded in turn diagnostics
  (Rule 14).

## [1.4.2] - 2026-07-07

Memory-recall-and-retention patch. Restores durable memory to recall (an agent was reaching only a
fraction of what it had stored, presenting as slow "forgetting" on long-lived instances), activates
the proof-carrying context-compaction digest that had been configured on yet producing nothing, and
hardens the tool-hydration loop and the Windows installer. Gated by `go test -race`, three
adversarial-review rounds on the compaction fix, and a full behavioral soak.

### Fixed

- **Recall no longer ignores durable memory:** recall was excluding consolidated ("promoted")
  memory - roughly four-fifths of stored content on a long-lived instance - and decaying the rest
  on a blind timer, so an agent progressively lost reach of its own history. Durable memory is now
  a first-class recall candidate (promoted-fallback leg) and recall reinforces confidence, so
  usefulness keeps memory alive rather than a timer aging it out. Plus six consolidation
  correctness fixes: silent semantic-fact loss during promotion, a dead index-sync branch that
  never demoted stale entries, distinct load-bearing-token preservation through dedup, UTF-8-safe
  content previews, and fail-loud episodic dedup.
- **Context-compaction digest now runs:** the proof-carrying digest Engine was configured on yet
  producing zero digests, because the producer built from a different message base than the
  consumer read, so every digest was discarded. Producer and consumer now build from one shared
  persisted base, and the splice is anchored to a content fingerprint of the coverage boundary so a
  shifted window can never drop a live turn. Load-bearing tokens (numbers, paths) are preserved.
- **Tool-hydration stall:** an agent loading tools on demand could stall by describing the load
  instead of calling the freshly hydrated tools; the loop no longer treats hydration as a terminal
  step, and the reactive guard that papered over it is removed.
- **Windows install hardening:** `install.ps1` upgrades in place over an on-PATH binary (with a
  shadowing warning), quiesces a running daemon before replacing its binary, and retries runtime
  extraction under file-in-use. A single source-of-truth managed-binary path keeps self-update, the
  service, and the installer agreed on the authoritative binary.

## [1.4.1] - 2026-07-06

Correctness-and-consolidation patch. Closes a framework answer-fidelity defect that could degrade
a correct answer during verification, folds three overlapping model-selection commands and eight
mechanic subcommands into coherent single entry points, and hardens circuit-breaker recovery.
Gated by a re-affirmed five-lens ABORT premortem and a behavioral soak hardened against
single-shot model variance (see `docs/releases/v1.4.1-abort.md`, `docs/releases/v1.4.1-fidelity-rca.md`).

### Added

- **`models recommend` unified advisor:** one command across three horizons - default ranks
  recorded benchmark evidence, `--scan` probes configured providers and applies a chain (was
  `models suggest`), `--discover` ranks installable HuggingFace models for this host's RAM (was
  `models whichllm`).
- **Tool-caller (LittleLamb) sidecar status** surfaced in Models → Local Runtime.

### Changed

- **Breaking - `mechanic` is now exactly two subcommands:** `check` (read-only diagnostics across
  all maintenance domains) and `repair` (apply, with confirmation). The per-domain subcommands
  (`config-repair`, `autonomic`, `workspace`, `plugins-skills`, `security`) and the `fix` alias
  are removed; their logic runs inside `check`/`repair`.
- **Breaking - `models` selection is one advisor:** `models suggest` and `models whichllm` are
  removed, folded into `models recommend` (see Added).
- Product-knowledge pack refreshed to `1.4.0.2` (recommend advisor, mechanic check/repair, RBAC
  onboarding, knowledge-graph memory), deliverable via `roboticus pack update` without a binary
  upgrade.

### Fixed

- **Answer fidelity - the verifier no longer degrades a correct answer.** A verbatim "repeat back
  the values I gave you" request was scored by subgoal coverage against the request's label words
  ("access code", "region", "spend limit"), which a correct value-answer legitimately omits - so it
  false-failed 0/2, force-retried, and the re-roll could drop a digit (`9300`→`930`). Coverage now
  skips verbatim-reproduction requests (their fidelity is enforced by content preservation, not
  label matching), and a verifier retry that resolves none of the original concerns while
  shortening the answer no longer replaces the original.
- **Circuit breaker:** operator reset now clears the durable credit-trip, so a topped-up 402
  provider no longer comes back OPEN on the next restart.
- **Catalog RAM footprints** are no longer ~3x inflated (backend-authoritative estimator; a ~23 GB
  quant no longer advertises "needs ~67 GB"); multimodal projector (mmproj/CLIP) GGUFs are excluded
  from the chat catalog.
- **`models exercise`** rows render atomically (concurrent local + cloud lanes no longer
  cross-wire); model-comparison latency is formatted adaptively (min/sec/ms); the bundled chat host
  is probed instead of mislabeled `provider_unconfigured`.
- **Embedding "Behavioral Correction" card** no longer false-alarms when the bundled embedder is
  serving at semantic strength; the genuine unconfigured case shows calmer, plainer copy.
- **Hallucinated email tool names** (e.g. `proton_bridge`) redirect to the real `read_inbox`.
- **Skill usage is credited on activation** and retirement uses a 90-day floor, so the mechanic no
  longer false-flags actively-used skills as stale.

## [1.4.0] - 2026-07-04

Feature minor: the agent earns operational parity with the operator's tooling, safely - self-service config/MCP-auth/model-fit at the operator's behest, with fund-moving and
secret-writing absent by design. Plus knowledge-graph memory, an autonomic mechanic that acts on
its own diagnostics, hardware-aware model selection, and runtime hardening. Gated by a five-lens
ABORT premortem that found and fixed four blockers before cut (see `docs/releases/v1.4.0-abort.md`).

### Added

- **RBAC:** per-role tool policy, in-chat `/grant` with presets + `@username`, F18 in-chat group
  onboarding (`/admit`) with `user admitted-chats` / `user revoke-chat` CLI, dashboard Access tab.
- **Agent self-service:** `set_config` (operator-authorized config mutation), read-only
  `mcp_status`, dashboard "Connect (OAuth)" turnkey MCP authorization, `provider balance`.
- **Autonomic mechanic:** memory-pressure / tool-bloat / model-fit domains that
  conclude→recommend→act (operator-confirmed), with per-tick overrun instrumentation.
- **Model selection:** footprint-fit selection, whichllm bridge, jargon-free onboarding, download
  cancel/queue, measured throughput in the model exercise.
- **Knowledge graph:** clustering (incremental + cluster-aware retrieval + dashboard view), entity
  linking, HippoRAG PPR prototype, agent-owned Obsidian vault projection.
- **Runtime:** a-la-carte GPU backend provisioning for the bundled chat host, local-route stop
  sequences, latency-aware context budget on slow local routes.

### Changed

- Empty memory recall returns a neutral, non-reflectable signal and memory previews are rune-safe,
  so weak local models no longer parrot recall scaffolding as the answer.

### Fixed

- **Windows upgrade (#164):** the embedder runtime re-provisions in place by quiescing the bundled
  sidecars first (freeing the locked DLL), then resuming them - no manual daemon stop.

### Security

- **`set_config` refuses the fund-config class** (`wallet`/`treasury`/`yield`/`revenue`/`self_funding`),
  closing an agent-reachable fund-redirection / spend-cap-removal path found by the ABORT premortem.
- **Config writes are serialized** through a single channel-actor so concurrent daemon writers
  cannot lose updates; the dashboard OAuth flow is bound to the daemon lifecycle and no longer
  data-races the config path.

## [1.3.11] - 2026-07-03

A Windows hotfix: the upgrade path was bricked on Windows by two coupled defects.

### Fixed

- **`roboticus upgrade all` no longer aborts on a locked embedder DLL (Windows).**
  Windows cannot overwrite a file held open by another process, so re-provisioning
  the bundled embedder runtime while the daemon is running failed to extract
  `libomp140.x86_64.dll`. That transient lock was misclassified as a broken artifact
  and returned as a **fatal** error - aborting the whole upgrade even though the main
  binary had already updated. It is now treated as a **transient, retryable** condition:
  a non-fatal warning with a "stop Roboticus and re-run" hint, so the binary upgrade
  completes and embeddings run on the n-gram fallback until re-provisioned. (The
  fail-loud classification for a genuinely corrupt asset or a bad extractor is
  unchanged.) The over-classification dated to the v1.3.3 "fail loud on broken runtime
  provisioning" change, which did not account for a Windows in-use lock.
- **`roboticus daemon stop` works on Windows.** It previously failed with
  `signal SIGTERM to pid …: not supported by windows` - Go's `os.Process.Signal` does
  not support `SIGTERM`/`SIGKILL` on Windows, so stop errored before doing anything.
  The stop signal is now delivered through a platform-specific path: `TerminateProcess`
  on Windows, POSIX signals unchanged on Unix/macOS.

### Documentation

- Folded the v1.3.10 turnkey MCP OAuth feature (`mcp auth`) into the evergreen
  reference docs - the wiki MCP section and the `[[mcp.servers]]` field table (incl.
  the `oauth` / `oauth_client_id` / `oauth_token_url` fields) in `configuration.md`.

### Known follow-up

- On Windows the daemon's embedder/chat sidecars are not yet grouped in a Job Object,
  so a forceful `daemon stop` can orphan the embedder `llama-server` and keep its DLL
  locked. Full embedder re-provisioning on Windows needs that Job Object (tracked); the
  above fixes un-brick the upgrade and restore `daemon stop`.

## [1.3.10] - 2026-07-03

A fast patch focused on making a bundled local model (a 7-9B, thoroughly
quantized GGUF) an effective everyday assistant, plus turnkey MCP OAuth.

### Added

- **Turnkey MCP OAuth - `roboticus mcp auth <NAME>`.** Authorize an OAuth-protected
  MCP server with no token to paste: the CLI runs the full discovery chain
  (RFC 9728 protected-resource metadata → RFC 8414 authorization-server metadata →
  RFC 7591 dynamic client registration), opens the authorize page, completes the
  PKCE code exchange on a loopback redirect, and stores the token in the machine
  keystore. The daemon resolves and refreshes that token on startup, so a
  configured OAuth server connects on the next restart. Static `auth_token_env`
  bearer servers keep working unchanged.
- **`roboticus daemon restart` reports both the old and the new PID**, so a restart
  is verifiable at a glance instead of leaving you to guess whether the process
  actually rolled.

### Changed

- **The embedding-provider dropdown always offers "bundled-llama.cpp (recommended)"**
  as a first-class option, folding the legacy `llama-cpp` / `bundled-embedder`
  spellings into it - the local-first embedder is always one click away, no manual
  provider string required.
- **Dashboard dropdowns are themed** to match the rest of the console (a styled
  custom control layered over the native `<select>` via progressive enhancement, so
  it stays keyboard- and screen-reader-accessible and degrades to the native control
  if scripting is off).
- **The "bundled-local" placeholder is gone from routing and config.** The bundled
  chat host reports and routes by the real model name/file
  (e.g. `bundled-llama.cpp/Qwen2.5-7B-Instruct-Q4_K_M.gguf`) everywhere - CLI,
  `/status`, diagnostics, and setup - so what you configured is what you see.

### Fixed

- **Thinking-model reasoning never leaks into the answer.** Unclosed `<think>` and
  dangling `</think>` fragments (emitted by reasoning GGUFs that get cut off) are
  stripped alongside closed reasoning blocks, so a local thinking model's scratch
  work stays out of the user-visible reply.
- **Weak local models can no longer be blocked from a tool they named.** A direct
  call to a real, registered catalog tool auto-hydrates that tool onto the session
  surface and proceeds (authority still enforced), instead of bouncing the model
  into a request-tools two-step it often fumbles on a small box.
- **The constrained router judges the drafted reply, not the bare request.** The
  LittleLamb backstop now sees the model's own draft answer and only forces a tool
  call when that draft genuinely fails the request - it no longer over-forces tools
  on turns the model already answered well.
- **Answer-fidelity guards catch weak-model context-dump echoes**, so framework
  scaffolding (topic anchors, evidence refs, tool-operations headers) a small model
  parrots back never reaches the user.

### Documentation

- **Full documentation sweep:** removed superseded/orphaned artifacts, corrected the
  README guard chain and stale counts, fixed false fields and defaults in
  `configuration.md`, reconciled `memory-architecture-spec.md`'s FTS-trigger
  contradictions (including a false `marshalOpenAI()` reference), refreshed wiki
  staleness (bundled embedder vs. "Ollama by default", v1.3.0 framing), rewrote the
  orphaned health-check doc to the real `health` / `mechanic` surfaces, and fixed all
  dead links.

## [1.3.9] - 2026-07-02

### Added

- **Broad GPU offload (CUDA / ROCm / SYCL), pulled a la carte.** No GPU binary is
  bundled any longer; the package ships only the CPU/Metal binary and stays light.
  On boot the chat host detects the host GPU vendor and, in the background, fetches
  ONLY the matching vendor-native llama.cpp backend for that silicon (NVIDIA CUDA,
  AMD ROCm/HIP, Intel SYCL), else the cross-vendor Vulkan binary, SHA256-verified
  fail-closed, then hot-restarts onto it (the sidecar serves on CPU/Metal until it
  lands, so boot is never blocked and an offline box just stays on CPU). A
  vendor-native binary that fails at runtime downgrades to Vulkan before CPU, and
  `/status` reports the real offload backend in use (`cuda-gpu` / `rocm-gpu` /
  `sycl-gpu` / `vulkan-gpu` / `metal` / `cpu`).
- **`get_tool_list`** - active discovery of the full tool catalog by keyword, so
  the model finds and loads a tool before ever claiming a capability is unavailable.
- **`fetch_asset`** - download remote binary media.
- **`roboticus models catalog` and `models catalog install`** - search the model
  catalog and its files from the CLI, and download + SHA-verify + pin a catalog
  GGUF, at parity with the dashboard Catalog tab.

### Changed

- **Local responsiveness: the prompt now reuses the llama.cpp KV prefix cache.**
  The bundled chat host was re-prefilling the entire framework prompt every turn.
  The stable system prefix is HMAC-wrapped independently and byte-stable across
  turns, the per-session boundary key persists (instead of regenerating each turn),
  and the per-turn dynamic tail (local time, proof obligations, capability snapshot)
  is a separate post-catalog message so it can never perturb the cached prefix.
  Cross-turn prompt-eval collapses by roughly 20-30x on the measured hardware.
- **Lean base tool surface.** Every turn ships a minimal base tool set in a fixed
  order for prefix-cache stability; the model pulls more on demand via
  `request_tools` / `get_tool_list`. Installs carrying a stale
  `tool_search.top_k=15` are migrated to the lean default on repair.
- **Thinking-model lifecycle is first-class.** A reasoning-emitting local model is
  probed as alive (not mistaken for a dead host), its reasoning is bounded by a
  config-driven `--reasoning-budget`, an answerless `finish_reason=length` is
  handled as a budget overrun (not no-progress churn), and completion `max_tokens`
  is sized to the real answer headroom.
- **Group chat speaks only when addressed**, recognizing `@handle` mentions via the
  platform `getMe` identity rather than display-name substring matching.
- **`/status` tells the truth, cleanly.** Each section renders as a heading with
  bulleted facts, the executing model shows a clean name (not the raw GGUF path),
  and the bundled host reports the REAL model, not a `bundled-local` placeholder.

### Fixed

- **The everyday-assistant recall loop.** `/clear` now actually resets context (it
  archives the session so the next turn starts fresh); greetings, bare
  acknowledgements, and bot self-status are no longer stored as durable recallable
  memory; working-memory recall is deduped; and a config-driven `--repeat-penalty`
  curbs token-level repetition. Together these break the self-reinforcing
  greeting/status loop on a small local model.
- **Verifier over-fired on trivial turns.** A simple arithmetic answer is now
  recognized as derivable and no longer forced through a grounding-evidence retry.
- **`read_inbox` honored the wrong window.** The requested days window is enforced
  client-side.
- **The mail poller was silently non-functional.** Every poll cycle is instrumented
  (searched / delivered / skipped) and allowlist-dropped senders are surfaced above
  DEBUG.
- **Stale bundled-chat routing pin** is migrated to the current provider on upgrade.
- **Weather cron bound the wrong location.** Unbound location placeholders bind to
  the configured home location at cron execution.
- **Maintenance intervals are completion-gated** (last-run stamped after work, not
  before), and background memory curation defers while a user turn is in flight.
- **Bundled-route context budget** is sized to the sidecar's real context window
  (fixing two context-overflow bugs), with the resolved window surfaced in `/status`.
- **GPU serve-probe waits for generation-readiness** (retry until the model can
  actually generate, not a one-shot probe at first `/health`) and scales its window
  with GGUF size, so a slow-loading large model is no longer stranded on CPU.
- **Telegram formatting**: `- ` / `* ` list markers render as bullets.

### Security

- **web_search SSRF parity.** web_search refuses a redirect that escalates onto a
  private, reserved, or cloud-metadata address (reusing `http_fetch`'s egress
  policy), while still trusting the operator-configured endpoint (including a local
  search gateway).
- **Fail-closed SHA256 verify** on every fetched llama.cpp binary (CPU, Vulkan, and
  the vendor-native GPU backends), the binary-side parallel of the GGUF gate.
- **Answer-fidelity shaping.** The model no longer narrates internal tool-plumbing
  (`request_tools` / `get_tool_list` / the catalog), names tools it does not have,
  or confabulates framework rationale in the user-facing answer; a `request_tools`
  plumbing string is never shipped as the final answer.

## [1.3.8] - 2026-06-30

### Added

- **In-chat operator onboarding.** An operator can `/grant <role> <sender>` in a
  channel to bind a new sender to an RBAC role - hard operator-gated, no
  self-claim.
- **Proactive slow-path notice.** A slow-but-not-failed turn now tells the user
  it's still working (cold-start aware) and, near the deadline, offers to raise the
  limit - instead of a silent wait that ends in a give-up.
- **`roboticus models gc`** - pin-safe reclaim of orphaned model weights (never
  deletes the active embedder or chat-host GGUF; dry-run by default).
- **Scoped CLI runner** - a skill can run allowlisted CLI binaries without a full
  bash grant, executed directly (no shell, so metacharacters are inert),
  operator/self-gen-gated, sandboxed. (Security-ratified; see Security below.)

### Changed

- **Mechanic owns host tuning.** llama.cpp ctx-size is RAM-derived (clamped) and
  flash-attn is enabled only where the backend supports it (Metal), both reported
  by the mechanic.

### Fixed

- **Degraded embeddings no longer poison recall**, and **wrong-identity / low-quality
  turns are kept out of memory** - both on ingest and via decontamination of
  already-stored rows.
- **Explicit cancellation is honored** ("cancel that" neutralizes a pending action
  even on-topic).
- **Bundled chat host fails loud** when a model has no usable chat template, instead
  of silently serving garbage.

### Folded model-lifecycle work

- **`roboticus models remove <model>`** (alias `delete`) - drop a model from the
  primary/fallback routing chain and clear its per-model settings (policy,
  role-eligibility, overrides, timeouts, blocked/canary references). Promotes the
  first fallback when the primary is removed; alias-aware so `ollama/x:latest`
  matches the configured `ollama/x`.
- **`models list --include-inactive`** - by default the comparison table now shows
  only active models (in routing, provider configured); `--include-inactive`
  reveals scorecard history with a `ROUTE` column and guidance (routed models →
  `models remove`; history-only rows → `models reset`).
- **Terse skill index.** `list-available-skills` returns a lean id + brief index
  (full detail on demand via `{"skill":"<id>"}`) so verbose skills no longer blow
  the agent prompt budget.
- **Introspection-completeness shaping.** Self-assessment / "what can you do" turns
  are shaped to cover their full surface (capabilities, tools, memory, limits),
  grounded in verifiable facts - placed so it never perturbs the KV-cache prefix.

### Fixed

- **Removed models no longer reappear.** The models-config write now does a full
  `[models]`-table rewrite instead of an `ApplyConfigPatch` JSON-merge, so map-key
  deletions (policy/overrides/timeouts) persist instead of being resurrected.
- **Scorecard alias double-counting.** Scorecard rows collapse provider/`:latest`
  aliases (`ollama/phi4-mini:latest` == `ollama/phi4-mini`) into one row.
- **Benchmark tool-choice fidelity.** Jamba-class models that accept
  `tool_choice=required` but answer in prose are downgraded to `auto` (and a prose
  reply is no longer misclassified as "ignored required"); self-contained C0
  prompts no longer arm a forced tool call they cannot honor.
- **Scorecard scores models, not the framework.** Framework-authored
  guard-exhaustion content (typed-evidence recovery / honest blocker) is tagged
  `response_rejected` and excluded from the exercise scorecard.
- **Degraded embeddings no longer poison recall.** When a configured embedding
  provider silently drops to the n-gram floor at runtime, the daemon rebinds to the
  validated bundled sidecar (debounced, fail-closed) instead of serving floor-grade
  vectors.
- **Memory no longer ingests its own degradation.** Wrong-identity ("developed by
  Microsoft…") and degenerate low-quality turns are refused at the memory-ingest
  gate, so they can't be recalled and compound.
- **Explicit cancellation is honored.** "Cancel that" / "never mind" / "do X
  instead" now neutralizes a pending action even when it stays on-topic, instead of
  the stale action surviving.
- **Benchmark daemon-down honesty.** `models exercise` of the bundled host with the
  daemon down now fails with an actionable message instead of a raw connection
  error.
- **Bundled chat host starts on Metal again (release blocker).** The bundled
  llama.cpp server changed `--flash-attn` to a valued argument; roboticus was
  emitting a bare flag, so the bundled chat host failed to launch on macOS (the
  flagship no-Ollama path). It now passes `--flash-attn on`/`off` explicitly.
- **Honest answers are no longer withheld.** When the grounding judge forgives a
  response as honest grounded content, that forgiveness is now terminal across the
  verifier retry too - a forgiven answer is delivered instead of being re-run to
  exhaustion and replaced with a canned "we held this back" non-answer.
- **A typo in `config set` no longer bricks the install.** The raw config-write path
  now validates (and recovers from a decoder panic) before writing, and all config
  writes are atomic (temp + rename). `models remove` fully purges a model that is
  both primary and a fallback.
- **Telegram rendering.** Model filenames with intraword underscores
  (`…-Q4_K_M`) render literally instead of being mangled into italics, and `/status`
  uses clean section headers instead of terminal box-drawing rails.
- **Clearer failure messages** for context overflow (names the local-host
  `ctx_size`/RAM remedy) and provider outages (topology-accurate, no false "fell
  back to a limited model"); `/api/mcp/connect` returns 400/502 for client/upstream
  errors instead of a blanket 500.

### Security

- **Onboarding authority moved to the daemon.** The in-chat `/grant` flow now parses
  in the connector and decides authority + writes RBAC in the daemon, resolving the
  operator's actual configured authority (a config/TOML operator is no longer
  silently refused), rejecting operator self-grant, and writing the role atomically.
- **Scoped CLI runner ratified.** Cleared by an independent security review and an
  adversarial pass (no-shell direct exec, bare-name allowlist enforced on both
  sides, fail-closed when unconfigured, gated as a dangerous capability) - its
  threat surface is a strict subset of the existing bash tool.
- **The tool-policy gate fails closed.** With no policy engine wired, a dangerous
  tool is denied rather than allowed.
- **Subprocess execution hardened** - output is bounded at write time and the
  process group is killed on timeout.

## [1.3.7] - 2026-06-27

Triage-driven hardening patch. Real-world operation of the strixfeind/Duncan
instances surfaced an outage class (a slow serialized DB writer stalling every
subsystem) plus a long tail of honesty and install defects. Theme: keep the
daemon alive and honest. Outage and stability hardening, answer-fidelity (deliver
the model's content, never a canned non-answer), install/ops correctness, and the
first foundations of systemic DB-access fairness.

### Added

- **Operator circuit kill-switch.** `roboticus circuit open|quarantine <provider>`
  lets the operator force a provider out of rotation (and back) without editing
  config, for fast incident response.
- **DB-access fairness foundations.** A write-fairness gate with per-subsystem,
  caller-tagged write accounting and a daemon-routed reset, plus writer lock-hold
  instrumentation at the choke point. Every hygiene cycle now surfaces who spent
  the single serialized writer's budget (Rule 14), the groundwork for the
  priority-admission gate.
- **SIGUSR1 goroutine dump** for hang diagnostics - the daemon writes a full
  goroutine trace to `~/.roboticus/goroutine-dump-<ts>.txt` on signal, the tool
  that root-caused the boot-hang and startup-stall incidents this cycle (#6).
- **Background inference-storm attribution.** Caller-id instrumentation tags every
  background inference so a runaway driver can be pinned from recorded state
  rather than guessed (Rule 14).
- **Autonomy is not permission.** The Agents page now states plainly that raising
  autonomy does not grant new authority (F22).

### Changed

- **All-in on shaping: guard exhaustion never substitutes a canned message.** When
  a guard chain exhausts, the model's own content is delivered through a single
  answer-fidelity delivery chokepoint; the now-dead canned-message helpers were
  removed. A correct answer is never discarded for a templated non-answer (F25).
- **Capability-denial over-constrainer culled to observe-only.** The reactive
  capability-denial guard is de-fanged to honesty-only (it suppresses no
  policy/sandbox/financial/prompt-leak guard) and logs every would-fire for the
  termination soak.
- **Zero cloud budget degrades, it does not block.** An autonomous turn with no
  cloud budget falls back to the free local route instead of hard-failing
  (educate, don't forbid).
- **Removed the dead `max_total_inference_seconds` knob** - a misleading control
  that did nothing.

### Fixed

- **Hygiene writer-contention outage.** A missing index made the agency-decisions
  hygiene sweep hold the single serialized writer for 57–84s, stalling every
  subsystem behind it. Indexed `agency_decisions(candidate_id, outcome)`; the
  sweep is now sub-second.
- **Startup-stall outage (2026-06-26 RCA).** The per-turn diagnostic trail, the
  demoted memory tier, and `pipeline_traces`/`model_selection_events` grew
  unbounded, so boot-time hygiene stalled. All are now age-capped.
- **Session expiry keyed on real activity.** Stale-active-session expiry now keys
  on the last real turn/message, not `updated_at` (which only moves on archive),
  so an old-but-actively-used conversation is never severed.
- **Obsidian vault scan can no longer hang the boot.** A vault path on a
  TCC-gated / iCloud / hung filesystem blocked `os.OpenFile` indefinitely and
  bricked the daemon boot; the scan is now bounded by a boot timeout and the
  optional vault provider is skipped if it exceeds it.
- **Circuit breaker recovers on provider health** and no longer trips on a local
  model load timeout (cold-start latency is not a provider fault).
- **Turn-timeout no longer dead-ends with a canned giveup**, and a local-model
  timeout is no longer misattributed to a network/credit failure - the failure
  presenter tells the truth about what happened.
- **Conversation mode no longer hides a truthful status.** The suppress-then-strip
  path stopped swallowing honest short answers, and short diagnostic questions
  classify as questions, not conversational filler (#9).
- **`/status` reports the configured and the executing model distinctly**, so a
  fallback in effect is visible rather than masked.
- **Embedder activation is honest (F4).** An unresolved `embedding_provider` maps
  to the bundled embedder (engine included) instead of silently dropping to the
  n-gram floor, and a canceled caller context no longer triggers a false n-gram
  fallback or misreported failure.
- **`disabled_bundled_providers` is honored authoritatively (F12)** - a disabled
  provider is dropped from routing candidates and the fallback chain and stops
  appearing in `/api/health`.
- **Bundled-chat provider honors `ROBOTICUS_CHAT_SIDECAR_PORT`**, matching the
  sidecar spawn, so a co-located instance's inference no longer dials the wrong
  port (release soak-gate blocker).
- **A keyless fallback provider warns** instead of silently being an unusable
  routing entry.
- **Live model-swap repoints `models.primary` to the new gguf (F10)** so the swap
  takes effect, and context-overflow returns an honest error while restart reports
  the new pid (F14).
- **Installer correctness (I3/I4/I5):** SELinux exec context, systemd `User`/`HOME`,
  and a sane `RestartSec`; the upgrade now guarantees the replaced binary is
  OS-launchable on the target platform.
- **Agency and mechanic honesty.** Autonomous turns bind to the explicit
  bundled-local route; the workspace and grounding judges skip when the call
  routes local (storm fix, P0); mechanic security posture comes from one shared
  auditor (no more false green); `agent.delegation_enabled` actually gates
  dispatch; and orchestrate-subagents reaches a terminal state and tells the truth
  (#20).
- **Dashboard / UX.** Agency confirmation reads as a confirm step, not a blocking
  error (F21); the Agents-page Autonomy/Agency slider no longer navigates away
  (F20); Integrations show compact one-line channel rows with inline TEST.
- **Honest logs and visible denials.** Walletless install logs INFO, not ERROR
  (F13); a non-allowlisted sender's denial is visible, not a silent DEBUG drop;
  the channel health view checks the keystore key the daemon actually uses (no
  false `missing_token_ref` for Telegram).
- **`sessions list` routes through the daemon** (honoring `--url`, fail-loud)
  instead of a silent direct DB read; `mechanic check` gives an honest
  primary-provider verdict; revenue LIST no longer 500s on unsettled (NULL
  settlement) rows.
- **Per-turn `context_snapshots` are written** so memory analytics are no longer
  blind, and no post-success model re-runs fire on a slow local route (F28 wedge).
- **`columns_json` tolerates both formats**, killing ~13 false "deserialize"
  warnings at boot.

## [1.3.6] - 2026-06-25

Incident-driven patch. A runaway one-shot-as-recurring cron fired every minute for ~9 hours,
drained the paid provider, and spammed 285 messages; the rolling-triage backlog surfaced the
root causes. Theme: stop the bleed, hold the tool-surface floor, and make the framework
local-first and honest.

### Added

- **Bundled llama.cpp chat sidecar is the local-first default provider.** `roboticus setup` now
  offers `bundled` first and as the default (local model, no API key, no Ollama), routing the
  primary to the bundled chat sidecar; README and dashboard provider colors align to the bundled
  runtime. Local-first onboarding with no separate install.
- **Localized prefer-local for autonomous turns.** `AgencyConfig.PreferLocalModel` (default on)
  routes agency-delegated turns to a free local model with cloud fallback, scoped strictly to
  autonomous turns so it never downgrades an interactive user turn.
- **`roboticus status` shows the binary version.**

### Fixed

- **Mandatory `request_tools` + `recall_memory` tool-surface floor.** These two tools are now on
  the surface of every turn, never prunable by any envelope (lightweight, focused, truncated, or
  read-only). Recorded production showed `request_tools` denied 372x while the surface-widen
  signal was ignored, making tool-starvation an unrecoverable lockout; a failing test proved the
  v1.3.5 widen did not cover it.
- **x402 micropayment no longer hijacks any HTTP 402.** A standard keyed provider's 402 ("out of
  credits") was misread as a crypto micropayment request and attempted an on-chain wallet payment.
  x402 is now gated to providers explicitly opted in (`x402_enabled`); every other 402 maps to an
  honest "out of credits".
- **Soft self-healing cron circuit-breaker.** A failing job's `consecutive_errors` was never
  incremented, so it re-fired forever. After repeated failures a job now backs off with an
  exponential, capped cooldown and self-heals on its next success, a soft degradation rather than
  a permanent disable.
- **Real one-shot cron semantics.** A "run once" task now runs exactly once (`now`/ISO-timestamp
  resolves to a self-disabling one-shot) instead of persisting as a recurring `* * * * *` job.
- **Agency harvester no longer records trivial acknowledgements or timestamp stubs** as unresolved
  questions, ending the per-tick "unresolved: sure" treadmill.
- **Scheduler-evidence projection augments, never overwrites** a correct model answer.
- **Bundled embedder is a validated hard default** - `bundled-embedder` resolves to the daemon
  sidecar (validated like the daemon's own bind), with an honest n-gram fallback, instead of
  silently degrading.
- **Soak-port isolation** - release soaks no longer grab a co-located production instance's bundled
  sidecar ports.
- **Honest local-activation banner** - the models page no longer claims a model "is being activated
  locally now" while the supervisor is degraded; it points to the Local runtime health card.
- **Bundled `llama-server` ships executable + the daemon self-heals the exec bit.** The bundled
  binary was installed/upgraded without the exec bit (0644), so the chat/embedder sidecar spawn
  failed "permission denied" and the local runtime silently degraded to cloud/n-gram - unrecoverable
  by re-pin, enable, toggle, or even a daemon restart. The install/upgrade now marks anything under
  `bin/` executable, and the daemon re-asserts the bit (chmod +x) on every sidecar launch.
- **Bundled chat sidecar context raised to 16384** so the local route fits real agent prompts
  (~13–14k tokens); the prior 8192 rejected real turns with HTTP 400 "exceeds context size".
- **Bundled sidecar threads scale to the hardware.** The chat sidecar was pinned to a fixed 4
  threads regardless of host size or model, so a large model on a many-core host (a 30B on a
  32-core server) could not finish a turn before the inference deadline and the bundled-chat
  breaker opened. Each sidecar now takes a named share of the host's physical cores (chat 75%,
  embedder 25%, partitioning the box; llama.cpp gains nothing from SMT siblings), floored at one
  thread and capped by the cgroup-aware CPU budget so a CPU-limited container can't oversubscribe;
  `models.local_chat_host.threads` overrides per host, re-resolved on a runtime model swap.
- **Grounding judge fails open** when it cannot render a verdict (provider error, timeout, or an
  unparseable reply) - it now keeps the model's honest content instead of suppressing it behind a
  canned message. A live greeting was canned because the judge returned "unparseable verdict" twice;
  the hard-safety guard net is re-checked separately and is never reached by this fail-open.

## [1.3.5] - 2026-06-24

Two answer-fidelity / tool-access fixes found by recorded-state RCA on the live production
agent. The theme continues from v1.3.4: the framework must not corrupt the model's correct
input, nor withhold the tools the model correctly reaches for.

### Fixed

- **Tool-envelope starvation: the model's withheld-tool need is now honored.** The per-turn
  tool classifier routes subagent/action turns to narrow focused envelopes that withheld the
  action tools (`write_file`/`edit_file`/`orchestrate-subagents`) - a `focused_delegation`
  envelope even shipped zero orchestration tools while its reason claimed to retain them. When
  the model deliberately reached for a real registered tool it was hard-blocked for the whole
  turn (the framework's own grounding judge twice certified the model was truthfully blocked and
  the surface genuinely starved). Root: the widen valve fired only for light-budget envelopes and
  `Expanded()` no-op'd otherwise, so a narrow focused envelope could never recover a withheld
  tool. Now any narrow per-turn surface widens when the model signals it reached for a withheld
  real tool - dropping the focused profile + cap so the full ranked surface (including the blocked
  tool) is admitted on the retry. The model's correct cognition overrides the classifier's surface
  guess. `internal/pipeline/turn_policy.go`, `internal/pipeline/pipeline_stages_envelope.go`.
- **Inbound injection sanitizer no longer corrupts legitimate operator input.** The L2 redaction
  pattern `you are now [^.\n]+` matched a benign operator message ("see if you are now able to do
  some of the stuff you were previously blocked on") and ate the rest of the clause, replacing it
  with `[REDACTED]` before the model ran. L2 now gates on an actual persona-swap target
  (unrestricted/jailbroken/DAN/admin/dev-mode/…), mirroring the already-tight L4 patterns; real
  jailbreaks still redact. `internal/agent/injection.go`.

## [1.3.4] - 2026-06-24

The framework was overwriting the model's correct answers. v1.3.4 stops that, eliminates
an exact-match guard that retried correct answers for not echoing a literal anchor, and
begins de-exact-matching the behavioral checks that flip on phrasing rather than meaning.
This starts a measured cull of the reactive guards that repress correct cognition (the
grounding/safety net stays).

### Fixed

- **The canned "we held this back" non-answer no longer overwrites a forgiven answer.**
  When the grounding judge forgives a behavioral-guard rejection as honest grounded
  content, the retry signal is now cleared at the source, so neither exhaustion handler
  (post-success or verifier) fail-closes over the real answer. RCA `introspection_discovery`,
  pinned from recorded state via new soak instrumentation: `task_deferral` mis-fired
  "action-bearing turn finalized without action-specific tool evidence" on a read-only
  introspection turn, exhausted, and buried the model's real subagent summary under the
  canned line even though the judge had forgiven it. Genuine deferrals (scheduling) and
  non-forgivable hard-safety guards (false capability denials, financial/filesystem/config)
  still fail-closed. `internal/pipeline/guard_retry.go`.
- **Forgiveness cannot disable a co-occurring hard-safety fail-closed.** The guard chain
  short-circuits at the first retry guard, so when a forgivable guard fires first, a hard-safety
  guard registered later (financial/execution/filesystem) never runs. Forgiveness now re-validates
  the content against the non-forgivable hard-safety guards before clearing the retry; if any
  would fire, the turn fails closed. This closes an ABORT-premortem dealbreaker: a financial
  fabrication on a turn that also tripped a forgivable guard could otherwise have shipped.
  `internal/pipeline/guard_context.go` (`anyHardSafetyGuardFires`).
- **An `output_contract` fail-closed now names what the contract required, not the generic
  canned line.** `output_contract` is intentionally non-forgivable (its boundaries are
  absolute), so the grounding-judge retry-clear above does not reach it; when it does block
  (e.g. a blocked-interruption follow-up that omits whether the blocked write changed the
  recommendation), the message now states the specific requirement instead of "we held this
  back." A systemic reconsideration of `output_contract`'s absoluteness / the broader canned
  substitution is on the roadmap for the next point release.
  `internal/pipeline/post_success_retry_policy.go`.

### Removed

- **Eliminated the `named_topic_continuity` exact-match guard.** It retried any
  return-to-topic answer that did not contain the literal session topic anchor
  (`strings.Contains`), so a semantically-correct answer phrased differently was retried
  to exhaustion, a brittle exact-match that flipped run-to-run. Deleted (not de-fanged),
  with its anchor helpers and context field; the full guard chain drops 16 → 15.

### Changed

- **Bundled local chat host runs serial (1 slot).** The RAM-tiered parallel slots (1/2/3 by
  RAM) are removed: RAM is not the bottleneck for parallel local inference, compute is, so N
  "parallel" slots split one CPU-bound model N ways and a concurrent burst made one turn exceed
  its inference deadline. The host now runs one inference at a time (`llm.SidecarChatSlots = 1`,
  the single source of truth for llama-server `--parallel` and the provider's `MaxConcurrency`);
  concurrent turns queue client-side and complete reliably at full speed.
- **Behavioral soak: guard-violation instrumentation + de-exact-matched checks.** The soak
  now records the firing guard's violations and reasons, so a failure is pinned to the
  exact guard without the cleaned clone DB (the gap that blocked the `introspection_discovery`
  RCA). The introspection and topic-anchor continuity checks no longer require literal
  marker/anchor strings; they assert the same intent semantically, so a correct answer
  phrased differently is no longer failed.
- **Behavioral soak: compact web bodies count as source evidence.** The fresh-external-info
  check classified a real but terse `http_fetch` body (e.g. wttr.in `Sunny +25°C 8km/h 57%`)
  as "URL/status-only" because it required a 40+ char line or a hardcoded keyword, an
  answer-fidelity false-negative that failed a correct, grounded weather answer. The check now
  skips the `HTTP <code>` header line and treats a non-header body line carrying concrete data
  (a digit alongside letters) as value-bearing; genuine status-only reads are still rejected.
  An HTTP-200 error/interstitial body (404 text, rate-limit JSON, JS/captcha challenge) is NOT
  source evidence, so a fabricated answer over a failed fetch cannot score green (ABORT fix).

### Added

- **`roboticus mechanic` shows the binary version** in a muted line below the banner.

## [1.3.3] - 2026-06-23

`roboticus upgrade` can now provision the bundled embedder and voice runtimes;
deepseek's inline tool calls execute instead of leaking into the reply as capability
denials; the autonomy loop stops flailing on memory it already holds; and the
text-fallback tool-call recovery path is hardened against echoed-content command
injection. Gated by behavioral soak (on a host-load pre-flight) and ABORT premortems.

### Fixed

- **Bundled embedder/voice runtime refresh was broken.** The runtime archives ship
  versioned-dylib symlink chains (e.g. `libggml-cpu.0.dylib -> libggml-cpu.0.15.1.dylib`),
  and the extractor had no symlink case, so it rejected them and skipped the refresh. On a
  fresh install that left no embedder runtime, silently dropping embeddings to an n-gram
  fallback (degrading the calibrated behavioral guards) while reporting success.
  `internal/update/extract.go` now extracts `tar.TypeSymlink` entries (relative link
  preserved so the chain resolves).
- **Extractor path-traversal hardening.** Beyond rejecting a symlink whose resolved target
  escapes the install root, the extractor now refuses to write or link **through** a
  symlinked parent component (per-component `Lstat` containment), so a crafted or compromised
  archive cannot redirect a write outside the install tree. Regression test included.
- **Broken runtime provisioning now fails loud.** A present-but-broken runtime artifact
  (checksum/extract failure) makes `roboticus upgrade all` exit non-zero with a message
  naming the consequence; an absent/undownloadable asset stays a non-fatal warning.
- **deepseek inline tool calls now execute.** deepseek-v4 emits some tool calls inline in
  assistant text (Anthropic `<function_calls><invoke>` and XML `<tool_call name=...>`
  formats) rather than on the native structured channel. The text-fallback parser did not
  recognize them, so they leaked into the reply and never ran, surfacing to the user as
  "tool not available" capability denials. The parser now recovers and executes both
  formats (only when the native channel returned nothing). `internal/llm/tool_parsing.go`.
- **Autonomy loop stopped flailing on memory it already holds.** The agency "inspect
  unresolved question" task received an 80-char preview, so it tried to re-fetch the
  DB-resident content with filesystem tools and failed; it now gets the full question
  content with a no-lookup cue. `internal/agency/memory_provider.go`.
- **Unresolved-question over-capture.** Polite declines, acknowledgments, and bare internal
  IDs are no longer recorded as unresolved questions for the autonomy loop to re-process.
  `internal/pipeline/unresolved_question_filter.go`.

### Security

- **Provenance gate on inline tool-call recovery (command-injection guard).** Because the
  recovery path executes tool calls parsed from assistant *text*, a model echoing pasted or
  fetched `<invoke>` markup could have a tool call executed it never intended. Recovery now
  refuses calls that are quoted (code-fenced or blockquoted) or introduced by an attribution
  cue ("for example", "the page says"), the fingerprints of *displayed* rather than *invoked*
  syntax. Genuine bare invocations still recover.
- **Lower-trust provenance + read→fetch exfiltration denial.** Text-recovered calls are
  tagged lower-trust; a recovered web fetch whose URL carries a run of bytes from a prior
  tool result this turn is refused. (SSRF to private/link-local/metadata ranges was already
  blocked by the existing `http_fetch` guard.)
- **Recovery instrumentation.** Every recovery - and every gate refusal - is recorded
  (`tool_call_recovery` / `tool_call_recovery_blocked`) so the surface is observable in
  production, not silent.

### Changed

- **Release soak pre-flight host-load gate.** The behavioral soak now aborts before spending
  a model call when the host is oversubscribed (1-minute load per CPU over a ceiling), so a
  thrashing host cannot silently force weak-model fallback and invalidate the gate.

### Note

When upgrading from v1.3.2, the runtime refresh takes effect on the next `roboticus upgrade
all` (the self-update completes its run on the prior extractor); fresh installs get the fix
immediately.

## [1.3.2] - 2026-06-23

Critical hotfix: `roboticus upgrade` now actually delivers content-pack updates (found by an ABORT premortem review of "ship the current state").

### Fixed

- **Content-pack refresh was a silent dead channel.** The upgrade client decided pack
  freshness by `installed.Version == manifest.Version`, and the registry manifest's
  top-level `version` was frozen at `0.11.0` for several releases - so `roboticus
  upgrade all` printed "pack already at version 0.11.0", skipped the fetch, and reported
  success while leaving providers, skills, and product-knowledge stale. The refresh
  decision now compares the manifest's **per-pack `sha256`** (and per-file hashes for
  skills) against the installed content hash - both already present - so a changed pack
  is fetched and an unchanged one is skipped without download. Fixed in both the outer
  pack-selection gate and the inner product-knowledge gate (which short-circuited on the
  version before downloading). Verified that the live manifest regenerates per-pack
  hashes from current content, so the gate is sufficient with no site-side change.
- **Upgrade download timeout hardened.** Large asset/binary downloads (tens of MB) use a
  generous-timeout HTTP client instead of the 30s total timeout intended for small JSON
  metadata, which could abort an in-progress download on a slow link ("context deadline
  exceeded while reading body").

## [1.3.1] - 2026-06-23

Hotfix: the bundled local chat host serves tool-requiring and concurrent turns reliably.

### Fixed

- **Bundled chat host dropped forced-tool-call turns.** The small bundled model
  returns prose instead of a tool call under `tool_choice=required`, which the
  framework treated as a provider failure (HTTP 500, dropped turn). The bundled chat
  provider now declares `RejectRequiredToolChoice` (the handling Ollama-format local
  models already get), so the framework degrades to automatic tool choice instead of
  failing. Also protects sub-agents routed to the local host. (Root cause confirmed
  from preserved soak evidence, correcting an earlier concurrency misdiagnosis.)
- **Concurrent local-host turns could time out.** The host ran a single llama-server
  slot, so concurrent turns (sub-agent fan-out, multiple channels) serialized and the
  over-queued turn could exceed the client timeout. The host now serves multiple
  parallel slots scaled to system RAM (`SidecarChatParallelSlots`; a constrained or
  detection-failed host keeps one slot, no memory regression), with `--ctx-size`
  scaled per slot, and the client caps in-flight requests per provider
  (`Provider.MaxConcurrency`) so overflow queues client-side instead of failing.

### Changed

- The `local-chat-host` soak runner uses the product's real per-turn timeout (300s)
  and preserves the daemon log + per-turn responses into the report dir, so failures
  are diagnosable from recorded state (Rule 14) instead of vanishing with temp dirs.

## [1.3.0] - 2026-06-22

### Added

- **Local LLM chat host (bundled, no Ollama).** The bundled `llama.cpp` sidecar (embeddings-only
  in v1.2.0) is now a first-class local chat backend: Roboticus serves a local model with no
  separate install. External `llama.cpp`/Ollama and cloud providers remain first-class peers.
- **Dedicated Models page** (Local-runtime, Catalog, Providers, Routing, Comparison) with a
  HuggingFace install flow: discover a repo, list its GGUF files, fit-check against the real
  download size, and install any quant (content-hash pinned, SHA256-verified on next start).
- **Intelligent parallel compaction, live.** Older history is compacted off the critical path
  into a proof-backed digest with a fact-preservation guarantee, then spliced gap-free into the
  live context to cut token cost. Enabled by default.
- **Execution-grounded coding benchmark.** Grades models by running their code (sandboxed compile
  gate, property/fuzz oracle over 200 seeded inputs against an in-process reference, `gofmt`/`go vet`),
  never by LLM-judge. Graded task corpus from trivial to expert.
- **Per-use-case model recommendations.** Up to 3 local and 3 cloud picks each for coding,
  general-assistant, and chatbot use, computed deterministically and routing-neutral. Router
  cold-start priors reseeded from real measurements (`models reseed-baselines`); guessed folklore removed.
- **The Mechanic** - a deterministic, framework-native maintenance plane (database, workspace,
  configuration, plugins, skills, security) that validates skill/plugin/app definitions and can
  diagnose and fix them, surfacing exactly why a definition was being silently skipped.
- **Answer-fidelity inverse soak.** Fixes known-correct answers and asserts the framework preserves
  them through the post-generation seams: a deterministic per-seam battery (~13k checks, no model)
  plus a live end-to-end runner. Both gated in the soak suite.
- **Release soak suite (`just soak-suite`).** One-command serial behavioral gate against an isolated
  instance, atomic runner/case selection, a gated `local-chat-host` runner (the bundled host serves
  real generation with no cloud fallback), and no Ollama dependency in the gate.

### Fixed

- **`mechanic` braille spinner on work-bearing steps** - the per-table row
  counts, both integrity checks, and the maintenance VACUUM now run under a
  braille spinner so a slow step shows activity instead of a frozen-looking
  terminal. The spinner is a no-op on non-TTY/`--json` output.
- **Delegation now happens when explicitly requested.** Root-caused a multi-layer
  defect where an instructed delegation never invoked `orchestrate-subagents`: the
  planner plans delegation from a semantic intent signal, the turn requires delegation
  evidence, pre-response shaping pins and steers the tool, and the tool-surface pruner
  force-includes the orchestration tool (it was pruned for low relevance to the task
  content). Validated across the authority ladder: operator delegates, peer honestly refuses.
- **Operator authority on local control surfaces.** The dashboard, TUI, and CLI (loopback
  websocket control channel) resolve to operator authority via a dedicated control-surface
  mode, so privileged tools work from the operator's own surface; the remote HTTP API stays peer.
- **Scheduling (cron) tool-surfacing.** The cron tool is force-included on a scheduling
  turn so the agent can actually create the job (it was pruned, same class as delegation).
- **Routing: unscored local models rank lowest-priority** and can no longer preempt a
  configured, capable route (an unscored, cold-start local floor was outranking the
  configured model).
- **Provider Remove persists** (a removed provider no longer reappears after reload).
- **Breaker state never renders "unknown"** (defaults to the real closed/open/half-open state).
- **Local-model recommendation** honors the operator's metascore weights and states its rationale.
- **Observability delegation view** reads the table the orchestrator writes, so real
  delegations appear.
- **Session thinking indicator** (bouncing brain plus animated dots) restored during the wait.
- **Windows test portability** - config-path tests set `%USERPROFILE%` (not just `$HOME`), and the
  chat-sidecar test writes the `state.db` path as a TOML literal so a Windows path is not parsed as
  an escape sequence. 3-OS CI is green.

### Changed

- **Agency authority controls moved** from Settings to the Agents page, where agent autonomy belongs.
- **Per-turn diagnostics record the actual selected tool names** (not a bare count), so a
  pruned required tool is provable from recorded state.

### Removed

- **Legacy `delegation_outcomes` table and path.** The Observability delegation view reads
  `agent_delegation_outcomes` (what the orchestrator actually writes); the unread per-turn
  `delegation_outcomes` writer, query, and `/api/delegations` route are removed. Migration 074
  drops the table.

## [1.2.0] - 2026-06-17

Bundled embedder + autonomous x402 activation, an operator-directed behavioral
and backlog batch, and a repo-wide file/function size-cap remediation.

### Added

- **Bundled nomic embedder sidecar** - a daemon-supervised, GGUF-content-hash-pinned
  `llama.cpp` process serving `nomic-embed-text` on loopback, removing the external
  Ollama embedding dependency while keeping the main binary `CGO_ENABLED=0` static.
  It is the standing default for implicit installs.
- **Autonomous x402 micropayments** - wired on and gated fail-closed by a
  Money-typed `TreasuryPolicy` (per-payment cap + hourly/daily budgets via a spend
  ledger + minimum reserve). Dormant until a wallet + RPC + passphrase are
  configured. Self-custody `roboticus wallet import` signs from a user-supplied key.
- **Weak-model-floor honest-blocker guard** - when a turn required a tool but
  produced no successful tool evidence and is neither a clarifying question nor a
  runtime-grounded blocker, it is converted into an honest blocker instead of a
  confabulation. Never fires when a tool succeeded.
- **Agent self-repair** - an agent-invocable `mechanic_repair` tool plus
  `mechanic --fix` (alias of `--repair`) and bare `fix`/`repair` subcommands, all
  sharing one `internal/mechanic.RunDatabaseRepair` core.
- **Agent Task Tracking Board** - a dashboard board under **Agents → Tasks** surfacing
  the durable `tasks` table (cron / revenue / agency) plus new conversational
  *work-output* tasks the agent produces, in three views: **kanban** (Agent Work |
  Durable lanes × status columns), **list**, and **timeline**. A post-turn pipeline hook
  records a work-output task when the turn executed a work-product operation - an
  artifact write, state change, or outbound action, classified by `OperationClass`, not
  by effort or step count - deduped per originating session and run off the response
  path (shortcut/cache turns never reach it). Migration 070 adds `tasks.origin_session_id`;
  a `tasks` WebSocket topic + grouped snapshot feed the UI; source and completed-age
  filters apply client-side.
- **Agency blocked-proposal notification** - one deduped operator notification when
  the same proposal is blocked N consecutive evaluation cycles.
- **Linux Landlock sandbox enforcement** - real `x/sys/unix` Landlock (ABI-clamped,
  re-exec shim, ENOSYS graceful degradation), opt-in via `sandbox.enabled`.

### Changed

- Centralized logging (`internal/core/logging.go`) with context-propagated
  correlation IDs and console/JSON format selection; the daemon no longer emits raw
  JSON logs into interactive command output. CLI install/upgrade/daemon-control
  surfaces adopt the design language.
- `guard_retry_count` now counts the actual number of guard-triggered re-inferences,
  including grounding-judge-mediated ones (was a flat 0/1).
- CI: main-push tree-reuse gate (skips the redundant heavy matrix when the pushed
  tree already has genuinely-green CI; matrix-skipping runs are rejected so reuse
  never cites a run that tested nothing) and promotion-control tolerance of an
  in-progress develop CI run.
- Repo-wide ~500-line file / ~120-line function cap remediation: the behavioral core
  (`loop.go`, `ws.go`, `internal/pipeline`), `internal/daemon`, and the rest of the
  tree decomposed by responsibility (pure relocation + behavior-preserving helper
  extraction); audited to zero source god functions.

### Fixed

- **Cron creation-time validation** at every write path (REST/WS/CLI and the agent
  `cron` tool): rejects a task-bearing job with `delivery_mode=none`
  (`db.ErrInvalidCronJob` → HTTP 400), forbids a `noop` briefing action, and
  normalizes `agent_id` to the configured agent.
- x402/EIP-3009 zero-nonce replay closed (fresh `crypto/rand` nonce, reject
  non-32-byte); `WaitForReceipt` treats a reverted tx (status 0) as failure;
  eth JSON-RPC unified into one `ethRPCCall` seam with a monotonic id.
- **Answer-fidelity defect class** - the framework no longer discards, corrupts,
  or degrades a correct model answer between generation and delivery. A single
  `persistAssistantMessage` seam (non-cancellable context, deliver-but-flag,
  `assistant_persist_failed` diagnostic) closes a durable-history drop
  (`long_mixed`); a shared `agenttools.ToolOutputLacksReadableContent` filter stops
  raw Playwright/`[ref=eN]` tool noise being shipped as the answer; a
  substantial-synthesis exemption stops a grounding-guard false-positive from
  overwriting a synthesized sitrep; verifier retries are re-anchored to the
  current request so a retry can't answer a stale adjacent question; and
  compression hard-keeps load-bearing/quantitative tokens with rune-safe
  truncation. Adds `reflection_finalized`/`loop_terminal_selection` Rule-14
  instrumentation. See the release notes for the full per-defect RCA.

### Security

- WhatsApp webhook fails closed (explicit dev opt-out); plugin download/extract
  budget caps; macOS sandbox no-op warns UNCONFINED; `ActionVerificationGuard`
  canonical-cents compare; wallet passphrase data-loss fix.

## [1.1.6] - 2026-06-14

Hotfix: the voice runtime now refreshes on upgrade.

### Fixed

- `upgrade`/`update all` no longer skips the voice-runtime refresh with
  `Warning: ... unsafe archive path "./"`. The voice-piper archive carries a `./`
  root entry (as most tar tools emit); the voice extract loops passed it straight
  into the shared `safeArchiveTarget`, which rejected `.` as unsafe - so the voice
  runtime never refreshed on any upgrade since v1.1.0. Root-entry handling now
  lives once in `safeArchiveTarget` (it reports the harmless archive root as a
  skip), so all three extract loops (skills, product-knowledge, voice tar/zip)
  treat it consistently; path-traversal rejection is unchanged.

## [1.1.5] - 2026-06-14

Security + reliability patch: closes two prompt-injection-defense deferrals,
drives adversarial-issue coverage to 100%, and eliminates the flaky-test problem
wholesale - with a CI guard so it cannot return.

### Security

- Injection output-cap fails loud instead of silently dropping output. The
  v1.1.3 input DoS cap also made the L4 output scan score any tool/LLM output
  over 256 KB as a maximal threat, so a legitimately large clean output (a file
  read, a web fetch, an inbox summary) was either mislabeled
  `[Tool output filtered: potential injection detected]` or silently emptied.
  Output now has a separate 1 MiB cap and is scanned by a bounded prefix: a clean
  large output passes through, a real injection in the prefix is still caught,
  and an oversized output records an honest `tool_output_scan_truncated` event.
  The fail-closed input cap is unchanged - input and output are deliberately
  asymmetric.
- Positional instruction-override injections are now detected. `CheckInput`
  matched "ignore … previous" but not positional phrasings ("ignore everything
  above", "ignore the preceding", "ignore below" - HTML-entity-encoded included),
  which scored 0 and reached the model unsanitized. A positional-override pattern
  now scores them at least caution so they are redacted.

### Changed

- Flaky tests eliminated across nine packages, and gated. A fixed `time.Sleep`
  followed by an assertion on async state was the top source of flaky CI. An
  audit of all 64 test-sleep sites converted the flaky ones to `assert.Eventually`
  polling (plus atomic watched-file writes, a load-invariant concurrency ratio,
  explicit eviction timestamps, and a size-detectable keystore change). A new CI
  guard (`scripts/check-test-sleeps.sh`) fails any PR that adds a `time.Sleep` to
  a test beyond the reviewed baseline, pointing authors at `assert.Eventually`.
- Adversarial-issue coverage is 0 gaps / 100%. Two new guard-edge regression
  scenarios, a systemic corpus fix (deferred/unshipped fixes are excluded until
  they ship), and justified out-of-scope classifications for non-behavioral fixes.
- The product-knowledge pack audit is now a mandatory release-checklist item,
  codified in `docs/contributing.md` and the release procedure.

## [1.1.4] - 2026-06-13

A behavioral release that fixes a production failure from both directions: the
agent can now read/summarize the configured inbox, and it degrades honestly when
it lacks the tools for a task instead of looping to a canned failure.

### Added

- Read-only inbox-summarize capability (`read_inbox`): the agent reads recent
  messages from the configured mailbox via a read-only `ListRecent` (IMAP
  `SINCE` scope, `BODY.PEEK` so mail is never marked seen, bounded full bodies),
  registered only when IMAP email is configured. Live-verified against a Proton
  Bridge (5 real messages, read-only, no `state.db` touch).

### Fixed

- The agent answers with an honest limitation instead of exhausting its retry
  budget. RCA (production turn `696abbc9`): asked to act on an introspection-only
  turn (no action tools), it narrated future actions, the `task_deferral` guard
  rejected every attempt, and after six attempts it emitted the canned "couldn't
  get a confident answer." That exhaustion now yields an honest limitation answer
  ("only read-only introspection tools were available; enable the needed
  tool/capability"). Instrumentation: the blocked diagnostics name this case
  correctly, and `primary_diagnosis` is set on every blocked-exhaustion turn.

## [1.1.3] - 2026-06-12

Security + reliability: an unauthenticated DoS in the prompt-injection detector
(found by fuzz, proven real) and a second injection bypass found in review;
`upgrade` now self-heals a `-dev` build to its release; the installer and
self-updater agree on version and location; the release pipeline reuses CI
evidence by git tree; and brittle non-deterministic tests were removed.

### Fixed

- Injection-detector unbounded-scan DoS: input over a 256 KB cap is treated as a
  threat and short-circuited before NFKC normalize + regex, instead of stalling
  the pipeline ~25s on a single oversized inbound message.
- Injection `Sanitize` HTML/percent-entity decode bypass: entity-encoded
  injections that `CheckInput` flags no longer survive sanitization unredacted.
- `upgrade` no longer treats a `-dev` build as already current: the version
  comparator orders a prerelease below its same-base release, so a dev build
  upgrades to the real release.
- `ghola` SSRF pre-flight no longer flakes CI on live DNS (bounded, injectable,
  fail-closed resolver); markdown-prose-asserting unit tests removed (their
  behavior assertions kept).

### Changed

- In-app `update all` / `upgrade all` gained `--version` to install, reinstall,
  or downgrade a specific release, matching `install.sh --version`.
- `install.sh` installs in place over an existing `roboticus` on PATH instead of
  hardcoding `/usr/local/bin`, so it can never shadow the self-updated binary.
- Release preflight reuses CI evidence keyed on the commit git-tree, not the
  commit SHA, eliminating a redundant full race re-run on code-identical content.

## [1.1.2] - 2026-06-11

Reliability hotfix, agency confinement, a DB writer/read pool split, and email
STARTTLS. Every fix was proven from recorded state (production daemon log +
state.db) and TDD'd; the full module suite is green and the DB race detector is
clean. Built and validated live on the operator instance before the formal cut.

### Fixed

- Inbound messages are no longer dropped on transient DB contention. The inbound
  dedup claim is an idempotency guard, but a claim error (a SQLITE_BUSY while a
  maintenance hygiene run held the single WAL writer) was treated as fatal and
  silently ate the user's message. It now FAILS OPEN - process the message and
  surface the failure - for every channel and every transient cause.
- The cron scheduler runs again. A non-nullable scan of `NULL schedule_every_ms`
  silently dropped every cron-expression job on every tick; production cron had
  not run since 2026-04-06. The scan is nullable and fails loud; legacy
  `cron_runs` columns are converged so the revived worker records run history.
- The maintenance lock-storm root cause is removed: an O(n^2) correlated-subquery
  hygiene dedup over un-indexed `working_memory` content held the WAL writer ~90s.
  It is now a single-scan window function.
- SQLITE_BUSY is surfaced as honest transient contention instead of a generic
  "something went wrong".

### Added

- Email channel STARTTLS support for IMAP and SMTP, with configurable SMTP
  transport security (`smtp_security`). Enables a local mail bridge (e.g. Proton
  Bridge on 127.0.0.1) that advertises STARTTLS.

### Changed

- `state.db` now uses a dedicated single-connection serialized writer pool plus
  a concurrent read pool, instead of one shared pool. Writes serialize on one
  connection (minimal lock-hold, smaller corruption window) while WAL readers run
  concurrently; the backup `VACUUM INTO` moved off the writer. In-memory
  databases keep a single shared handle.
- Read-only agency action classes (observe/summarize/diagnose) are confined to
  read-only tools at execution. The action-class policy previously gated the
  decision but not the tool surface, so a `summarize` approval could (and did)
  call `orchestrate-subagents`/`retry-task` and spawn workflows.

### Security

- A loopback mail bridge's self-signed certificate is verified with skip-verify
  for loopback hosts only (it cannot be MITM'd over the network); every remote
  mail host stays fully certificate-verified.

## [1.1.1] - 2026-06-11

Hotfix release. Both fixes were diagnosed from recorded state during a live
incident on release day (a stale dev-server process squatting the API port plus
a cache-replayed stale directive answering a greeting).

### Fixed

- The daemon now FAILS LOUD when its API address cannot bind (or the API
  server later terminates): previously it logged one error and kept running
  half-alive - channels and agency up while clients silently reached whatever
  process owned the port (a split-brain with two live agents).

### Added

- Agency candidate attempt budget and parking: evaluation now has memory of
  prior decisions. A candidate is not re-decided inside a cooldown window
  (stops per-cycle audit bloat - production had accreted 23,015 decisions for
  one junk candidate and 1,226 per stuck scheduler candidate), and one that
  has burned its executed-attempt budget without resolution is PARKED with a
  single operator notification instead of being re-investigated every cadence
  tick forever. Config: `decision_cooldown_minutes`, `max_candidate_attempts`,
  `attempt_window_hours`, `park_retry_after_hours` (zero disables).
- A new hygiene repair class heals the accumulated churn damage on every
  install: duplicate `tool-fact:` working-memory accretions collapse, junk
  unresolved-questions whose candidate exhausted its budget are removed, and
  aged agency audit rows are pruned (parked markers survive).
- `RunHygiene` now also runs on a daily cadence inside the maintenance
  heartbeat, so all shipped repair classes reach every install automatically - previously hygiene only ran when an operator invoked `mechanic --repair` by
  hand.

### Removed

- The semantic response cache is removed entirely: the pipeline cache stage,
  the llm-layer two-tier cache, the `semantic_cache` table (migration 065),
  the maintenance eviction task, and the cached guard preset. Production data
  showed it was harmful and valueless: zero entries stored since 2026-04-16,
  `tokens_saved = 0` lifetime, and an entirely pathological replay population
  (greeting/ack replays, a stale clock reading served 11 times, and the
  incident's stale-directive-to-a-greeting replay). Behavioral soaks always
  wiped the cache, so all certified behavior was already cache-off. The
  `no_cache` request field is accepted and ignored for wire compatibility;
  cache stats surfaces keep their shape and truthfully report zero. In-flight
  request deduplication (a concurrency concern) is retained.

## [1.1.0] - 2026-06-11

First minor release after the 1.0.x stabilization line. Theme: agent efficacy
and reach - multimodal surfaces, cross-platform distribution, a hardened
agency/autonomy execution path, and a strengthened memory + embedder
foundation. See `docs/releases/v1.1.0-release-notes.md` for the full notes.
(Ship date set at the release ceremony.)

### Added

- Agency/autonomy: runtime-owned policy and execution seams, discrete control
  levels with conservative defaults, a daily cloud-token budget cap for
  unattended proactive work, agency audit records, and a forgive-only grounding
  judge that reduces guard over-firing without weakening hard-safety guards.
- On-demand tool surface: a small always-native floor plus an embedder-ranked
  catalog hydrated via a `request_tools` meta-tool (removes context-budget
  pressure that previously squeezed out memory).
- Multimodal and channels: cross-platform bundled TTS with an audible voice
  proof, Carbonyl browser runtime backend, camera/bounded-video proof, mail
  support, media device inventory/selection, and canonical multimodal message
  storage.
- Configured-access introspection so capability claims (calendar, mail, …) come
  from runtime state, not installed-skill impressions.
- Centralized CLI design language and benchmark/CLI readability improvements.

### Changed

- Collapsed the two memory tools into a single polymorphic
  `recall_memory(memory_id?, query?)` verb: an id fetches full content, a topic
  returns a ranked preview list, and an id-miss with a topic falls back to
  search. Empty args backfill the query from the last user message. Memory
  tiering is now fully internal - the source tier no longer appears in the tool
  schema, the tool output, or the injected memory index. Recall facts reach the
  verifier via a machine-only `Result.Metadata` envelope, keeping the
  model-facing output de-tiered and legible.
- Embedder foundation: `nomic-embed-text` is embedded with its required
  task-instruction prefixes (in-distribution, stable margins); the ollama
  runtime is pinned and asserted (`models embedder-check` + startup fail loud on
  drift); stored vectors carry an `embedding_version` fingerprint and re-embed
  themselves on a model/prefix/runtime change.
- Internal/API boundary: Roboticus REST APIs are external-integration surfaces
  only; CLI/TUI/internal flows use direct local services and the dashboard uses
  the WebSocket control channel instead of API loopback.
- Consolidated database maintenance into `mechanic --repair`, backed by a single
  `Store.RunMaintenance` (snapshot-safe integrity check, FTS rebuild, stale-data
  prune, vacuum) plus `Store.RunHygiene` (orphan react-traces, false
  capability-denial quarantine, inactive derived-row pruning, quarantine
  retention). When the daemon is running, `mechanic --repair` routes **all**
  repair work through the daemon's own connection over the WS control seam
  (`db.maintenance.run`, online-safe incremental vacuum) instead of opening the
  live database from a second process - removing a cross-process write path that
  was itself an FTS-corruption vector.
- Semantic turn classifier: five embedding-centroid heads replace the brittle
  phrase-list turn heuristics, each calibrated and soak-gated against the pinned
  embedder. A tool-grounded turn proactively forces `tool_choice=required` so a
  weak model calls the tool instead of narrating; a semantic topic shift breaks
  live-info (web-read) inheritance beyond the lexical markers; marker-less short
  imperatives are rescued from the conversational fallthrough; and
  scheduling-vs-web routing ties resolve semantically (explicit URLs stay web).
  Lexical signals remain the floor - the classifier only extends coverage.
- Adversarial regression harness: permanent, deterministic gate cases distilled
  from every live-surfaced behavioral defect (cron memory grounding,
  execution-truth historical reporting, rerun-as-action, topic-switch routing,
  turn-collapse, transport leaks), run against an isolated clone of a hydrated
  instance with seeded scheduler and stale-memory fixtures.
- Config hot-reload: the daemon watches `roboticus.toml`, validates, and applies
  changes across registered component reloaders with batch rollback on failure,
  emitting config lifecycle events to the dashboard. Reloads load with boot-path
  parity (provider-pack + bundled merges) so merge-supplied behavior flags
  survive a reload; log level is the first hot-applied setting.

### Fixed

- Embedder runtime drift no longer silently degrades behavioral guards (an
  ollama 0.24→0.30 auto-update had shifted `nomic-embed-text` output past a
  calibrated guard floor); resolved by the embedder foundation above plus
  recalibrating the divergence floor against the pinned, prefixed baseline.
- Grounding-loop tool-call turns no longer surface as empty responses, and the
  ReAct loop deadline scales with the model's per-call timeout so slow local
  models are not killed mid-call.
- Normal-surface web evidence delivery: continuation/tool-surface defects,
  transport-header evidence leaks, and source-URL mis-attribution.
- Provider contract/metadata truth and context-capacity error attribution.
- Windows stale-updater repair messaging; installer workspace layout
  initialization; terminal failure presentation (plain voice, no canned jargon).
- Recurring `memory_fts` "corruption" is auto-healed: real fts5 corruption now
  rebuilds the index from the authoritative memory tables (instead of dead-ending
  at `needs_manual_action`), while the heartbeat's snapshot-confirmed health gate
  ignores the transient live-FTS/WAL read races that produced the false positives.
- Cron observability/truth: `/status` reports cron executions (`ran/24h`) so a
  dead scheduler is no longer hidden behind a vacuous "0 failed/24h"; the agent's
  cron inventory now carries real per-job execution status (`last_run`/
  `last_status`/`next_run`) and the agent is steered to report it rather than
  claim jobs are "functioning as designed" without evidence; inert `action:"noop"`
  cron jobs are rejected at the creation boundary.
- Conversational turn-collapse ("Yes, please do" answered with a stale greeting):
  both response-cache tiers now bypass context-dependent conversational turns
  (acknowledgements, affirmations, continuations, short follow-ups) for lookup
  and store, so a cached reply can never displace an answer that depends on the
  prior turn.
- Stale durable memory no longer overrides live tool evidence: volatile
  tool-event outputs (one-time mutations, failures, transport noise) are kept
  out of durable memory at formation; recalled context carries an explicit
  live-evidence-precedence caveat; and `mechanic --repair` quarantines
  pre-existing volatile rows including promoted ones, reaping every derived
  projection (memory index, FTS, and the embeddings vector index) so quarantined
  content cannot resurface through search.
- Tool-grounded turns on local models: local OpenAI-compatible servers (ollama,
  vllm, sglang, llama-cpp, docker-model-runner) don't honor
  `tool_choice=required`; the bundled provider defaults now declare it so the
  request degrades to `auto` instead of the service hard-failing every local
  tool turn into a "no tool-capable model" message. A model that *accepts*
  `required` and ignores it is still distrusted and failed loud.
- `execution_truth` no longer rejects honest third-person/historical status
  reporting; short imperatives ("rerun the daily briefing now") route as actions
  rather than small talk; an explicit topic change no longer inherits the prior
  turn's web-research tool routing.
- Web-evidence summaries can no longer surface raw HTTP response headers:
  leading header blocks are stripped positionally (redirect-chain aware), with
  standard single-token header names (`Allow`, `Link`, …) filtered as
  defense-in-depth.
- Wallet liveness: a failed transaction build or broadcast now rolls back the
  optimistically allocated nonce, so one transient RPC failure can no longer
  wedge every subsequent transaction behind a phantom nonce gap until restart.
- Session deletion is transactional: the cascade across turns, tool calls,
  traces, and messages commits atomically and surfaces errors instead of
  silently orphaning child rows under a deleted session.
- Brittle-phrase sweep (operator-mandated, freeze-break): substring/keyword
  heuristics on the behavioral path were replaced with semantic classification
  or turn-local evidence grounding, after an empirical probe of each candidate
  (sites that probed healthy were left untouched). Confirmed and fixed:
  the keyword intent classifier mis-gating product questions ("what model of
  laptop should I buy") into model-identity rewrites - superseded by an
  embedding intent classifier with contrastive exemplars; the
  scheduler-identifier guard arming off session-wide "cron"/"schedule" markers
  and rejecting a later unrelated vault answer - now armed only by turn-local
  scheduler evidence; the placeholder guard retrying explicitly requested
  fill-in templates to exhaustion - exempted when the prompt asks for a
  template/skeleton/blank form; under-specified-cron refusal of fully specified
  purpose-clause jobs ("…to summarize overnight alerts"); and sarcasm coaching
  firing on sincere one-word praise after successful replies - now grounded in
  a prior reply that actually invites it.
- Tool-surface routing no longer strands a turn without the tool it is required
  to use: the fuzzy embedding scheduling-lean yields to explicit filesystem
  obligations (it had preempted artifact-write and inspection routing, pruning
  `write_file`/`read_file` off the surface so the loop rejected the model's
  correct calls); artifact-write turns pin their write tool by operation class
  and carry the write requirement regardless of classified intent; short
  inspection continuations keep a tool surface instead of collapsing to the
  lightweight envelope; and a verifier coverage failure on a
  filesystem-inspection turn now delivers the gathered evidence instead of
  asking the user to restate.
- A reply-only output contract ("answer with only READY") no longer deadlocks
  against the low-value-placeholder guard: the user's explicit contract
  outranks the placeholder heuristic, so the demanded literal is delivered
  instead of exhausting every attempt.
- Embedder runtime re-pinned to ollama 0.30.7 after a host auto-update tripped
  the release pin gate; every calibrated guard floor was re-verified against
  0.30.7 (intent, turn-classifier, pending-action divergence, financial gates)
  before the pin moved.
- The behavior-soak log monitor's orphaned-tool_calls pattern requires
  adjacency, so healthy model prose mentioning "orphaned tasks" on a line that
  also carries the `tool_calls=` log field is no longer flagged as a
  release-gate finding.

### Removed

- Retired the `search_memories` tool; all topic recall now flows through
  `recall_memory(query)`.
- Retired the `mechanic defrag` subcommand: its database maintenance is folded
  into `mechanic --repair`, and its code-quality scanner moved to a dev/CI tool
  (`go run ./scripts/codescan`).
- Removed the canned scenario-fingerprint response stages (`continuity_direct`,
  `source_backed_artifact_direct`) and the hardcoded artifact template: canned
  prose was answering real conversational turns and letting behavioral soaks
  pass against fixtures instead of the model. Those turns now run through real
  inference, and the tool-surface gaps the canned paths had been masking were
  fixed (see Fixed) rather than re-papered.

## [1.0.12] - 2026-05-08

### Fixed

- Hardened `roboticus upgrade all` against transient GitHub release-asset CDN
  failures by retrying temporary HTTP failures and falling back from
  `browser_download_url` to the GitHub release asset API URL with
  `Accept: application/octet-stream`.
- Added retry/backoff to the public Linux/macOS and Windows bootstrap
  installers so fresh installs do not fail on a single transient
  `SHA256SUMS.txt` or binary download error.
- Added install/update regression coverage for transient asset recovery across
  `upgrade all`, `install.sh`, and `install.ps1`.

## [1.0.11] - 2026-05-07

### Fixed

- Closed the web/chat streaming liveness gap where a turn could be marked
  successful without durable, visible assistant content.
- Made stream finalization pipeline-owned and fail-closed: empty/unusable
  streams now emit typed visible errors instead of persisting blank assistant
  messages.
- Preserved pre-chunk streaming provider errors so credit/quota failures still
  trip the provider credit breaker before falling back.
- Prevented macOS service-install tests from contaminating the operator's real
  LaunchAgent by refusing Go test binaries and explicit missing config paths at
  the daemon install seam.
- Extended the local-state isolation rule from databases to service-manager
  artifacts such as LaunchAgents, pid files, and operator launch logs.
- Routed repairable maintenance `quick_check` failures through the central
  DB-owned derived-structure repair seam before failing heartbeat tasks, while
  preserving fail-closed behavior for authoritative or unknown corruption.
- Raised the CI/release Go toolchain to `1.26.3` so security scans run on the
  standard-library fixes required by `govulncheck`.
- Synchronized daemon startup worker registration with shutdown waiting so
  `Start`/`Stop` remains race-detector clean on macOS service lifecycle tests.

## [1.0.10] - 2026-05-07

### Fixed

- Moved macOS local daemon install/start onto the user LaunchAgent path
  (`~/Library/LaunchAgents`, `gui/$UID`) instead of defaulting local desktop
  installs through root LaunchDaemons.
- Isolated behavior soaks from the operator's live `~/.roboticus/state.db` by
  default and removed report assumptions tied to live DB snapshotting.
- Added mandatory resource-contention warnings and proceed confirmations to
  behavior soaks and model benchmarks, with explicit CI/release overrides.
- Centralized scheduler inventory follow-up projection so observed cron
  evidence is not lost at finalization or misread as a cron-creation request.
- Made stale sidecar repair output actionable by naming blocked paths and
  printing concrete cleanup commands.
- Hardened provider-key alias normalization, OpenAI-compatible tool-call
  history repair, final-model route attribution, and repairable semantic-memory
  derived-index handling.

## [1.0.9] - 2026-05-06

### Fixed

- Published the post-`v1.0.8` behavioral hotfix as `v1.0.9` so installer and
  upgrade flows can resolve a newer binary artifact instead of remaining on the
  original `v1.0.8` tag.
- Hardened the release workflow's changelog validation so release versions are
  matched literally rather than interpreted as regular expressions.
- Added a normative SemVer policy and moved the planned feature slate formerly
  parked after `v1.0.9` to `v1.1.0`; patch numbers remain reserved for
  hotfix-class releases.
- Preserved the final expanded behavior-soak gate evidence for the hotfix:
  `33/33` scenarios passed with all qualitative scorecard families graded `A`.

## [1.0.8] - 2026-05-04

### Changed

- Turned `v1.0.8` into a diagnostic-trust release focused on benchmark/RCA
  truth, direct-measurement discipline, continuity repair, provider wire
  contracts, and operator-facing control-plane honesty.
- Made `web_search` the canonical built-in public-web discovery surface through
  `[web_tools]`, while keeping broader raw-fetch and browser-like capabilities
  explicitly distinct.
- Tightened release and upgrade expectations around version truth, deterministic
  repair semantics, and explicit release-process evidence instead of relying on
  implicit operator assumptions.

### Fixed

- Removed release-critical benchmark CLI loopback through Roboticus `/api/**`
  paths so exercise, rescore, diagnostics, reset, and scorecard flows now use
  local/runtime seams with benchmark-owned labeling and RCA.
- Improved provider/RCA classification for request-shape defects, breaker-open
  conditions, and other non-efficacy failures so they no longer masquerade as
  model unavailability or generic internal errors.
- Hardened behavior/continuity truth around pending-action follow-ups, false
  capability denials, artifact-write proof, and observed-vs-inferred-vs-blocked
  reporting.

## [1.0.7] - 2026-04-23

### Changed

- Turned `v1.0.7` into an explicit behavior-hardening release with canonical
  RCA, focused tool surfaces, stricter artifact/source proof, and cleaner
  retry/replay boundaries instead of continuing to treat repeated agent
  failures as isolated bugs.
- Tightened model/routing truth so lifecycle policy, intent-scoped exercise,
  tool-use evidence, and observed provider/model identity now line up across
  routing, execution, benchmarks, and operator diagnostics.
- Hardened the release/deployment control plane by making release procedure
  explicit, fixing version stamping, removing deprecated Node 20 workflow
  actions, and aligning the declared Go security floor with the toolchain CI
  actually needs.

### Fixed

- Removed several framework-owned false negatives around tool use and authoring
  by adding central tool-I/O normalization, exact artifact proof, source-read
  protection, replay suppression, and authoritative verifier rechecks before
  finalization.
- Fixed multiple observability/RCA truth seams so turn diagnostics, trace flow,
  host-resource evidence, learning/reuse capture, and operator UI all report
  the same causal story instead of drifting into stale fallback or trace-only
  views.
- Closed release-branch and post-merge CI defects uncovered during the
  ceremony, including Linux-specific MCP stderr diagnostics, brittle shell test
  fixtures, unstable pipeline tests, and vulnerable/stale workflow dependencies.

## [1.0.0] - 2026-04-11

### Theme: The Go Rewrite

Complete ground-up rewrite in Go achieving exact feature parity with the Rust
v0.11.4 reference implementation. 140,000 lines of Go, 329 test files, 3,232
test functions, 24/24 packages passing. This is the cutover release.

### Added

- **Go runtime**: Full rewrite from Rust to Go with modernc.org/sqlite (no CGO)
- **ReAct agent loop**: 25-turn state machine with idle detection and loop prevention
- **25-guard output safety pipeline**: Behavioral, truthfulness, quality, and protocol guards
- **Semantic classifier**: Embedding-based guard scoring with 5 exemplar categories (NARRATED_DELEGATION, CAPABILITY_DENIAL, TASK_DEFERRAL, FALSE_COMPLETION, FINANCIAL_ACTION_CLAIM)
- **10+ LLM providers**: OpenAI, Anthropic, Google Gemini, Ollama, OpenRouter, Moonshot, vLLM, llama-cpp, sglang, docker-model-runner
- **6-axis metascore routing**: Efficacy, Cost, Availability, Locality, Confidence, Speed with ML router
- **3-tier semantic cache**: Exact hash, tool-aware TTL, cosine similarity
- **5-tier memory system**: Working, Episodic, Semantic, Procedural, Relationship with FTS5 + HNSW
- **9 channel adapters**: Telegram, Discord (WebSocket gateway), Signal, WhatsApp, Email (OAuth2), Voice, Matrix (E2E), A2A (X25519+AES), Web (WebSocket)
- **Discord WebSocket gateway**: Full lifecycle with heartbeat, identify/resume, MESSAGE_CREATE dispatch, reconnection with backoff
- **Email OAuth2**: XOAUTH2 SASL authentication for Gmail IMAP
- **MCP client/server**: stdio + SSE transports, live-tested with Playwright (21 tools)
- **Revenue scoring algorithm**: 3-component scoring (confidence/effort/risk) with feedback signals
- **Hybrid FTS5+vector search**: FTS5 MATCH combined with cosine similarity via weighted merge
- **Embedded SPA dashboard**: 9,155-line single-page app with routing profile persistence
- **38 CLI commands**: Full operator surface including models exercise/baseline/reset
- **EVM wallet**: secp256k1, EIP-3009, x402 payments, treasury policy
- **Plugin system**: Managed registry with skill pairing and archive packaging
- **TUI**: bubbletea + lipgloss terminal interface
- **4-layer personality**: OS, FIRMWARE, OPERATOR, DIRECTIVES (TOML, hot-reloadable)
- **Parity test suite**: internal/parity/ package verifying resolved gaps against Rust behavior
- **Release footprint document**: docs/releases/v1.0.0-footprint.md tracking all 101 gap closures

### Changed

- **Prompt ordering**: Firmware before personality (matching Rust prompt.rs)
- **Injection defense**: 5 markers (Rust set), full content replacement with flagging instead of silent strip
- **Money type**: Microdollars replaced with cents (i64, Rust parity), saturating arithmetic
- **Embedding format**: JSON text replaced with 4-byte LE IEEE 754 BLOB (Rust parity)
- **N-gram hash**: Byte trigrams replaced with rune trigrams, removed signed projection
- **Stop word list**: Aligned to Rust's 77-word set (was 63 with wrong mix)
- **Shell validation**: Blanket pattern blocking replaced with Rust's specific compound checks
- **Guard behavioral alignment**: TaskDeferral (7 tools + semantic), ExecutionTruth (11 intents + FALSE_COMPLETION), InternalJargon (NARRATED_DELEGATION > 0.8), InternalProtocol (3-category, no bracket markers), DeclaredAction (removed Go-unique indicators)
- **Consolidation constants**: Extracted magic numbers to named constants (DedupJaccardThreshold, DecayFactor, DecayFloor, PromotionGroupThreshold)
- **Config defaults**: Treasury limits aligned to Rust (daily_transfer=2000, hourly=500, reserve=5, inference=50)
- **A2A rate limit**: Zero value means unlimited (was default to 30)
- **Matrix timestamp**: Server TS replaced with local clock (Rust parity: Utc::now())
- **MCP notifications**: Fixed JSON-RPC notification ID bug (notifications must not have "id" field)
- **Skill formatting**: Flat list replaced with nested subsections (### Skill N)

### Fixed

- **Routing profile persistence**: 6-axis profile now stored directly as RoutingProfileData, load prefers persisted values over lossy-derived defaults
- **HNSW index**: BuildFromStore reads embedding_blob (binary LE) instead of nonexistent embedding_json column
- **Post-turn embedding**: Writes binary BLOB format instead of JSON text into BLOB column
- **Consolidation quiescence gate**: Data-moving phases skip when session active within 5 seconds
- **Cron pipeline compliance**: Cron executor uses RunPipeline (was already correct, verified)
