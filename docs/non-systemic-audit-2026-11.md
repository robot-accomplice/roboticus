# Audit: non-systemic code and duplicate decision paths

Date: 2026-11-23. Scope: the kopos-engine Go packages, about 200,000 non-test lines.

## What the audit looks for

One decision made in more than one place. A decision is a question the system answers, for
example "may this tool run here" or "is this channel a chat". A second copy of the answer is a
defect even when the two copies agree today, because a change to one does not reach the other.

This audit does NOT report style. Two helpers that measure different things for different
purposes are not a duplicate path.

Each finding states the harm, the evidence, and a keep-or-merge call. Each finding also states
its status. A1, A3, A4, A5 and A6 are fixed. A2 is open.

## Finding A1: two classifiers read one map, and only one reads the override

Severity: HIGH. Status: FIXED in 0ac0bdda. Was live.

Two functions answer questions about the same tool:

- `ReturnsThirdPartyText` (`internal/agent/tools/third_party_text.go:49`) asks "can this tool's
  result hold text from outside".
- `ResultIsFrameworkAuthored` (`internal/agent/tools/framework_authored.go:12`) asks "is this
  tool's result written by the framework".

Both read the shared `OperationClassForName` map. Only `ReturnsThirdPartyText` also reads the
`thirdPartyTextTools` override map.

The three calendar write tools are in both sets. Their operation class is `OperationDataWrite`,
so `ResultIsFrameworkAuthored` returns true. The override map puts them in
`ReturnsThirdPartyText`, which also returns true. The two answers contradict each other.

Harm: `refuseIfBusy` (`internal/agent/tools/calendar_write.go:59`, called at `:137`) marshals
other people's event titles, descriptions, locations, organizers and attendees into the Result on
the clash path. `mayCarryOutsideText` in `internal/agent/loop_approval_operator_chat.go:155` then
asks `ResultIsFrameworkAuthored`, gets true, and treats that result as framework text. Third-party
text passes the outside-content guard.

This is the class of regression the `thirdPartyTextTools` map was added in `5efaa3f9` to prevent.
Commit `875de064` stripped the untrusted marking from the same three tools because only the happy
path was checked.

Call: MERGE. One shared override consulted by both classifiers. Keep both functions: they answer
different questions and they fail closed in opposite directions, which is correct. Only the
override read is missing.

## Finding A2: the channel namespace is declared six times

Severity: HIGH. Status: one live hole, now closed; seven latent holes remain.

The set of platform or channel names is written in six independent places:

1. `internal/pipeline/config.go`, `resolveSecurityClaimUncapped`, mints `control`, `api`, `cron`,
   `listen` and `unknown`.
2. The API route handlers set `Platform:` literals: `ws_control_cron_sessions.go:173` writes
   `websocket`, `routes/agent_stream.go:40` and `routes/sessions.go:113` write `api`,
   `routes/cron_run_now.go:85` writes `cron`.
3. `internal/daemon/daemon_build_channels.go` holds the `channelRegistrars` table, whose `name`
   fields are compile-time literals.
4. Each adapter's `PlatformName()` in `internal/channel/`.
5. Each formatter's `Platform()`, and the `FormatFor` switch at `internal/channel/formatter.go:22`.
6. `internal/core/channel_names.go`, added in `00fd09d3`.

Nothing outside `internal/core` references the constants in (6). The adapters, the formatters, the
registrar table and the API handlers still carry their own literals.

Harm, measured: the operator-chat auto-approval used a denylist of system channels holding only
`control`, `api`, `cron`, `listen` and `unknown`. A grep of every production `Platform:` literal
returned eight more real names: `websocket`, `tui`, `video`, `camera`, `benchmark`, `agency`,
`voice` and `a2a`. Each read as a chat connector. `websocket` is the dashboard control surface and
resolves to Operator authority, so a gated call made from the dashboard auto-approved itself with
nobody in a chat.

Why a denylist cannot work here: the RBAC fast path in `resolveSecurityClaimUncapped` returns
`Channel: claim.Platform`, a caller-supplied string. A denylist cannot enumerate its own input.
An allowlist can enumerate its output, because `Router.Register` is called only from the fixed
`channelRegistrars` table, so the connector set is closed.

Commit `00fd09d3` replaced the denylist with the allowlist in `internal/core/channel_names.go`.
That closed the `websocket` hole. The six declarations remain.

Call: MERGE, in stages. Have the adapters' `PlatformName()`, the formatters' `Platform()`, the
`FormatFor` switch, the `channelRegistrars` table and the API route handlers reference the
`internal/core` constants. `internal/core` does not import `internal/channel`, and
`internal/channel` does import `internal/core`, so `core` is the correct leaf. The precedent
exists: `internal/mail/types.go:9` declares `PlatformEmail` and `internal/channel/email.go:65`
returns it.

## Finding A3: the read-only surface test is written three times

Severity: MEDIUM. Status: FIXED in 1f2c0706. Was latent.

The expression
`session != nil && session.ReadOnlyToolSurface() && !agenttools.IsReadOnlyExploration(name)`
appears in three places:

1. `internal/agent/readonly_surface.go:14`, the named helper
   `mutatingToolBlockedUnderReadOnlySurface`, whose only production caller is
   `internal/agent/loop_act_guards.go:183`.
2. `internal/agent/loop_dispatch.go:137`, inline, in the `request_tools` hydration loop.
3. `internal/agent/loop_dispatch.go:153`, inline again, in the companion-tool loop.

The three agree today, so no call is wrongly admitted now.

Harm: `loop_dispatch.go` states its own contract in a comment. It must "mirror
filterReadOnlyToolDefs so request_tools cannot re-admit what the read-only filter removed". A
change to the named helper, for example a second condition, does not reach the two inline copies.
The surface then advertises a write tool the turn may not use. The named helper carries the
fail-closed documentation; the two inline copies carry none.

Not duplicates: `internal/pipeline/readonly_tool_filter.go:20` is the pipeline layer, has no
session, and filters tool definitions before the model sees them. `internal/agent/loop_progress.go`
at `:150` and `:170` uses `IsReadOnlyExploration` for progress accounting, a different question.

Call: MERGE. Call `mutatingToolBlockedUnderReadOnlySurface` from both `loop_dispatch.go` sites.

Fix: both inline copies now call the helper. `TestReadOnlySurfaceRuleHasOneReadPoint` reads the
package source and fails when a second copy appears. The test was run against the pre-merge tree
to prove it can fail: `loop_dispatch.go` held two copies there.

## Finding A4: outbound text reaches a channel by two paths, and one skips the formatter

Severity: MEDIUM. Status: FIXED in 1f2c0706. Was live on Telegram.

`Router.SendTo` is the single transport primitive. Above it there are two paths:

- `Router.sendReply` (`internal/channel/router.go:202`) applies
  `FormatFor(platform).Format(content)` and records `raw_content` in the metadata.
- `approvalNotifier.send` (`internal/daemon/approval_notify.go:163`) builds the
  `OutboundMessage` itself, applies no formatter, and sets no `raw_content`.

`internal/daemon/daemon_handlers.go:238` also builds the message itself, but it applies
`FormatFor("voice")` on purpose, because the content is spoken. That one is correct.

Harm: live on Telegram. The first audit called this latent on a grep of
`internal/channel/telegram.go`, which holds no send code. The send path is
`internal/channel/telegram_send.go`. It reads `raw_content` at `:122` and sets `parse_mode` at
`:167`. `sendMessage` posts the content as MarkdownV2 first and falls back to the `raw_content`
text with no parse mode. The hand-built notice supplied neither the escaping nor the
`raw_content` fallback, so a notice naming `slack_post_message`, a request id with a hyphen, or
JSON tool input carried unescaped MarkdownV2 specials and had no plain text to fall back to.

Lesson: an empty grep result is not evidence until the searched file is proven to hold the code.

Call: MERGE. Have `approvalNotifier.send` use the same formatting the replies use.

Fix: `channel.FormattedOutbound(platform, recipientID, content)` builds the message.
`Router.sendReply` and `approvalNotifier.send` both call it. Calling `FormatFor` inside the
notifier was rejected: that is a second copy of the formatting decision, which is this finding.
`TestApprovalNotifier_BuildsTheMessageThroughTheSharedConstructor` pins the content, the
`raw_content` value and the idempotency key, and fails loudly if the chosen notice stops
exercising the formatter.

## Finding A5: the approvals queue has two readers and two sources of truth

Severity: HIGH. Status: FIXED in 3339fecd. Was live after every restart.

The pending queue is read in two ways:

- The chat decision path (`internal/daemon/daemon_approval_decision.go:42`) reads
  `db.ApprovalsRepository.ListPending(ctx)`, the DATABASE, and then calls `RestorePending` to put
  the row back into memory before it decides.
- The API route (`internal/api/routes/approvals.go:38`) and the dashboard state
  (`internal/approvalstate/state.go:6`) read `ApprovalManager.ListPendingJSON()`, the IN-MEMORY
  map, and never rehydrate from the database.

Harm: the in-memory map is empty after a restart. Live pending rows stay in the database and the
reconciler still owns them, but the approvals view and the dashboard show an empty queue. The
operator is told there is nothing to decide while a request runs out its timeout. The chat path
already knows the fix and applies it; the API path does not.

Call: MERGE. Both readers must read the database and rehydrate, exactly as the chat path does.

## Finding A6: the approval notice altered the arguments it asked about

Severity: MEDIUM. Status: FIXED in this change. Was live on every channel.

The notice quoted the tool input as plain prose. Every outbound message then goes through
`FormatFor(platform).Format(content)`, which converts Markdown. The quoted input is not Markdown,
so the formatter changed it.

Harm, measured on 2026-11-23 with the real formatters and the input
`{"text":"ping [1] **now** [see](http://evil.example/x)"}`:

- Telegram showed `{"text":"ping  *now* [see](http://evil.example/x)"}`. The `[1]` is gone and the
  bold markers are gone.
- Slack showed `{"text":"ping  *now* http://evil.example/x"}`. The link text is gone and the bare
  URL stands in its place.

An operator reads a notice to decide whether a call may run. The arguments in the notice were not
the arguments that run, so the operator approved a call they were never shown.

Two causes, both in the formatter layer:

1. `preprocess` (`internal/channel/formatter.go`) ran `bracketCitationRe` over the whole content.
   It deleted `[1]` on every platform, inside a code block as well as in prose.
2. The Telegram formatter emitted a code block line verbatim. A backtick in the line closed the
   block early, and a backslash was consumed by the MarkdownV2 parser, so `\n` in a JSON payload
   reached the reader as `n`.

Call: MERGE, in the formatter layer. The daemon writes one helper, `noticeInputBlock`, which both
notice texts call. It emits a Markdown code block, which is the Markdown that means "these bytes
are the content". Each formatter then honours the block in its own way.

Rejected: platform escaping inside the daemon. That is a second copy of a formatting decision,
which is Finding A4.

Fix: `preprocess` skips a code block. `telegramEscapeCode` escapes the backtick and the backslash
inside a block. `noticeInputBlock` puts the input in a block.

Tests: `TestFormatters_KeepTheBytesInsideACodeBlock` runs all eight formatters,
`TestPreprocess_LeavesACodeBlockAlone`, `TestTelegramEscapeCode`, and
`TestApprovalNotices_CarryTheToolInputUnchanged` on both notice texts. Each one was run against
the pre-fix code to prove it can fail. The first failed on all eight platforms with the old
`preprocess`, and on Telegram alone with the old block handling.

The fix also closed two bugs it was not aimed at. Before it, a backtick inside ANY code block
could end the block early on Telegram, and a backslash inside any block was dropped.

### Follow-up: the first fix failed open on an unclosed fence

The first version of the `preprocess` fix flipped a boolean on every "```". One unclosed fence then
exempted every line after it for the rest of the message, so all three strips stopped running on
text nobody had put in a block. A model writes a lone fence often enough for this to be live.

Fix: `fencedLines` counts the markers and pairs them. A lone trailing fence opens nothing.
Malformed input loses the exemption instead of gaining it.

Tests: `TestPreprocess_AnUnclosedFenceProtectsNothing` and `TestPreprocess_ProtectsEachClosedBlock`.
The first was run against the flip version and failed, with `[Tool result]` and `[7]` both surviving
past the lone fence.

Not changed, and why. An automated review also asked for `internalMetadataRe` and `orchestrationRe`
to keep running inside a block. They do not guard anything confidential. `[Delegated to ...]` has
one producer, `internal/pipeline/pipeline_run_stages.go:26`, and it prefixes the turn INPUT. No code
writes `[Tool call`, `[Tool result`, `[Internal` or `---orchestration` into outbound content, so
those patterns reach a formatter only when the model itself wrote them as prose. Running the two
strips inside a block would delete the first line of any quoted tool input that starts with one of
those words, which is Finding A6 again.

The Telegram formatter keeps its own single-pass fence flip in `Format`. An unclosed fence there
stops Markdown conversion for the rest of the message. That matches what the platform itself does
with the same text, and it deletes nothing, so it is left alone.

## Finding A7: a code fence is detected in fourteen places, and no copy measures the run

Severity: HIGH. Status: OPEN. The one live hole it opened is closed. The duplication is not.

The decision "is this a code fence" is answered in fourteen places. Eight are line-oriented state
machines that toggle in and out of a block:

- `internal/channel/formatter.go` lines 96, 138, 254, 331, 455
- `internal/channel/formatter_slack.go:27`
- `internal/channel/formatter_telegram.go:77`
- `internal/core/interview_service.go:50`

Six more detect a fence to strip it or to flag it, each with its own test:

- `internal/pipeline/pipeline_gaps_quality.go:78` (`Contains`)
- `internal/pipeline/post_success_retry_policy_webevidence.go:254` (`HasPrefix` on a lowered line)
- `internal/llm/tiered.go:141` (`HasSuffix`)
- `internal/agent/memory/llm_reranker.go:170` (`HasPrefix` plus two `Trim` calls)
- `internal/daemon/selfknowledge_grader.go:338` and `:365` (`Index`)

No copy measures the run length. CommonMark closes a block only on a run at least as long as the
one that opened it, so a block opened with four backticks may hold lines of three. Every copy here
ends that block on the first such line. The eight state machines then treat the rest of the text as
prose, and the six strippers cut at the wrong offset.

The live consequence, now closed. `truncateNoticeInput` in `internal/daemon/approval_notify.go`
joins the tool input into one line, and the input is model-controlled. An input that starts with a
backtick run makes a line that every `internal/channel` parser reads as a marker. The approval
notice then holds three markers instead of two, the pairing in `fencedLines` protects the wrong
range, and the quoted arguments are stripped. That is Finding A6 again, reached from the model side.

The platform renderers break on the same input in a second way. Slack and Discord end a block on a
three-backtick run anywhere in the text, not only at the start of a line, so an input that holds a
run in the middle ends the block early on those two platforms.

`noticeInputBlock` now refuses to quote an input that holds a three-backtick run anywhere, and
tells the operator to read the arguments in the approvals view. That covers both readers. Showing
altered arguments is worse than showing none. A single backtick is still quoted: inside a block
Slack and Discord render it literally, and the Telegram formatter escapes it.
Tests: `TestApprovalNotices_RefuseToQuoteAnInputThatHoldsAFence`, proven able to fail, and
`TestApprovalNotices_QuoteAnInputWithOneBacktick`, which pins the limit of the refusal.

The merge. One exported fence scanner in `internal/channel` that returns the block ranges of a text
and carries the run-length rule. The eight state machines call it for their ranges. The six
strippers call it for the first range. The scanner is then the one place that answers the question,
so a correction reaches all fourteen.

Not done yet, and why. The merge crosses five packages, and three of them use the answer to decide
what they send to a model, so it changes model input and needs its own measurement. Doing it inside
the A6 fix would have mixed a security fix with a behaviour change nobody has measured. The hole it
leaves open until then is the one closed above.

## Cleared

These were examined and are NOT findings.

- `IsReadOnlyActionClass` (`internal/agency/action_class.go:16`). One production consumer,
  `internal/agencyexec/pipeline_executor.go:58`.
- `MutatesAuthorityLayer` (`internal/agent/tools/semantics.go:314`). Both call sites are in
  `internal/pipeline/turn_policy_confinement.go`, at `:32` and `:38`.
- `classifyToolSource` (`internal/agent/tools/registry.go:80`). One call site, at registration.
- `filterReadOnlyToolDefs` (`internal/pipeline/readonly_tool_filter.go:16`). Two call sites, both
  in `internal/pipeline/turn_policy_filter.go`.
- The gated-tools config read. `effectiveGatedTools(cfg)` at `internal/daemon/daemon_build.go:98`
  is the one reader; its consumers are `daemon_build.go:224` and `benchmark_runtime.go:160`.
- Operator-id matching. `core.MatchesOperatorIdentity` has exactly two call sites,
  `internal/pipeline/config.go:231` and `internal/core/security_claim.go:316`.
- Redaction. `internal/redact/redact.go` holds the implementations.
  `internal/agent/tools/secret_redact.go` is a thin delegating wrapper, not a second
  implementation.
- `instructionExemptChannels` and `InstructionRefused`.
- Outbound transport. `Router.SendTo` is the single primitive. See Finding A4 for the formatting
  layer above it.

## Recorded, not findings

- 21 local truncate helpers coexist with the shared `internal/textutil/truncate.go`. Each measures
  a different unit for a different purpose. This is style, not a duplicate decision.
- A bare entry in `approvals.operator_sender_ids` expands to one route per registered adapter. For
  a requester who is not an operator the same notice goes to every platform. The duplicate for an
  operator requester is fixed; the general fan-out remains.
- `docs/superpowers/` was committed to the repository. It is agent scaffolding. It is deleted and
  ignored now.
