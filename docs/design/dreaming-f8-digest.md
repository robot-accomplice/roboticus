# F8: digest on close, measured

Status: measured again 2026-12-17, with a corrected replay. Result: the digest helps the prompt cache only when it does not force a fresh build. The prompt ledger now keeps the previous request across a reload-window slide, and defers a new digest while it can keep the previous request. With both changes, prefix reuse is 84% with the digest on or off, against 1% (on) and 51% (off) before. `[compaction] use_digest = true` stays the code default.

## Question

The dreaming plan (phase 2 item 4) asks for the prompt-cache effect of the runtime compaction digest before it is enabled. A digest replaces the older part of the reloaded history with a compact, proof-checked form. The risk: each new digest changes the start of the history, so a prefix cache (llama.cpp reuses the longest common token prefix of consecutive requests) must process the rest of the prompt again.

## Method

1. Take a store copy (2026-12-17: 194 replayed turns).
2. Replay every session with 3 or more user turns, turn by turn, in the daemon's order:
   1. Reload the last 50 persisted messages (`db.LoadRecentContextMessages`), and mark the messages before the last pause longer than `core.SittingGap` as an earlier sitting.
   2. Add the new user message.
   3. With `ROBOTICUS_F8_MEMORY=1`, give the builder a retrieval band made from the turn's question, so the band changes each turn, as the daemon's does.
   4. In arm "on", give the builder the digest that the producer writes after the previous turn, from that same 50-message window (`compaction.Engine`, no summarizer, kept only when the proof holds).
   5. Build the request with the context builder. Each arm has its own prompt-ledger entry.
3. For each turn, measure the request size, and the tokens that it shares as a prefix with the previous turn's request (reused). Uncached = size - reused. With `ROBOTICUS_F8_LOG`, the prompt ledger's keep-or-rebuild decisions and their reasons go to a file.

No model runs. The harness is `internal/agent/f8_digest_eval_test.go` (build tag `f8eval`).

## The first result is withdrawn

The first measurement (2026-12-17, 19% off and 26% on) built both arms of each turn with the same session ID. The prompt ledger keeps one entry per session ID, so each arm replaced the other arm's previous request, and every turn was built fresh. `ROBOTICUS_F8_SHARED_LEDGER=1` reproduces that fault. The first replay also had no retrieval band, and the daemon's band changes each turn.

## Result

Budget 24,576 tokens (the most common live input budget). 194 turns in each arm.

| Ledger | Retrieval band | Arm | Prompt tokens | Reused | Uncached | Reused share |
|---|---|---|---|---|---|---|
| shared (the fault) | no | off | 259,658 | 55,190 | 204,468 | 21% |
| shared (the fault) | no | on | 271,053 | 60,531 | 210,522 | 22% |
| before this change | no | off | 276,852 | 118,073 | 158,779 | 42% |
| before this change | no | on | 271,053 | 60,531 | 210,522 | 22% |
| before this change | yes | off | 363,061 | 186,545 | 176,516 | 51% |
| before this change | yes | on | 275,944 | 4,476 | 271,468 | 1% |
| after this change | yes | off | 916,116 | 774,367 | 141,749 | 84% |
| after this change | yes | on | 942,655 | 793,564 | 149,091 | 84% |

Why the requests were built fresh, before this change (band yes, both arms, 388 builds):

| Reason | Builds |
|---|---|
| A compaction digest replaced the history | 168 |
| The history was edited: message 0 differs (the 50-message reload window dropped its oldest message) | 90 |
| No previous request | 16 |
| A sitting boundary moved messages into an earlier sitting | 8 |

After this change (band yes, both arms): 147 builds deferred a new digest and kept the previous request. Builds made fresh: 21 consumed a digest, 19 for a moved sitting boundary, 16 with no previous request, 3 over the budget.

1. With the band, the digest made the cache worse, not better: every new digest made the ledger build a fresh request, and a fresh request puts this turn's band in front of the history. Reuse fell to 1%.
2. A reload-window slide also made the ledger build fresh, although the server still held the previous request.
3. After the change, uncached tokens fall by 20% (digest off) and 45% (digest on), against the same arm before.
4. The cost is prompt size: a kept request keeps the messages the window dropped, and the bands of earlier turns of the run. Prompt tokens per turn rise from about 1,600 to about 4,800. The budget bounds every request: a request that would exceed it is built fresh, with the digest, and starts the next run.

## The change

The prompt ledger (`internal/agent/context_prefix_ledger.go`) makes each request of a session extend the previous one.

1. `coveredHistory` accepts a history whose oldest messages aged out of the reload window. The history must still be at least as long as the stored messages the previous request held: a shorter history is a cleared or new conversation.
2. `buildRequestFromMessages` defers a new digest while the ledger can extend the previous request (`ledgerCanExtend`: the same head and tools, and a history that still holds the previous one). When the ledger must build fresh anyway, the build runs again with the digest. The ledger log line records `digest_deferred`.

Tests: `TestPromptLedger_NewTurnKeepsThePreviousRequestWhenTheReloadWindowSlides`, `TestPromptLedger_RebuildsWhenTheWindowHoldsNoneOfThePreviousMessages`, `TestPromptLedger_NewTurnKeepsThePreviousRequestWhenANewDigestArrives`, `TestPromptLedger_FreshBuildUsesTheDigest`.

## Not in this change

1. Moving the retrieval band of a fresh build from in front of the history to in front of the user message. After this change, 59 of 388 builds are fresh, and only builds whose history start is unchanged since the previous request can gain from the move (the 19 sitting-boundary builds, at most). The move also changes what the model reads on every fresh build, and an answer check needs model runs. The bound gain is too small to take that risk without the check.
2. Stale bands. A kept request holds the retrieval band of each turn of its run. Whether the earlier bands lower answer quality is not measured.

## Not measured

1. Answer quality with the digest or with longer kept requests. An answer check needs model runs on the live model server, and a measurement needs the live daemon stopped.
2. The real tokenizer. Token counts are the builder's estimate (`llm.EstimateTokens`).
3. The real retrieval band. The replay band is the turn's question cut to 600 runes. It changes each turn, as the real band does, but its size is not the real size.

## Reproduce

```bash
ROBOTICUS_F8_STORE=<store copy> ROBOTICUS_F8_OUT=replay.jsonl ROBOTICUS_F8_BUDGET=24576 \
  ROBOTICUS_F8_MEMORY=1 ROBOTICUS_F8_LOG=ledger.log \
  go test -tags f8eval -run TestF8DigestReplay -count=1 ./internal/agent/
```
