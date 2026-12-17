# F8: digest on close, measured

Status: measured 2026-12-17. Result: the digest lowers both prompt size and uncached prompt tokens. Enabling it is a configuration change: `[compaction] use_digest = true`, which is already the code default.

## Question

The dreaming plan (phase 2 item 4) asks for the prompt-cache effect of the runtime compaction digest before it is enabled. A digest replaces the older part of the reloaded history with a compact, proof-checked form. The risk: each new digest changes the start of the history, so a prefix cache (llama.cpp reuses the longest common token prefix of consecutive requests) must process the rest of the prompt again.

## Method

1. Take a store copy (33 sessions, 413 messages, 158 stored digests).
2. Replay every session with 3 or more user turns, turn by turn, in the daemon's order:
   1. Reload the last 50 persisted messages (`db.LoadRecentContextMessages`).
   2. Add the new user message.
   3. In arm "on", give the builder the digest that the producer writes after the previous turn, from that same 50-message window (`compaction.Engine`, no summarizer, kept only when the proof holds).
   4. Build the request with the context builder.
3. For each turn, measure the request size, and the tokens that it shares as a prefix with the previous turn's request (reused). Uncached = size - reused.

No model runs. The harness is `internal/agent/f8_digest_eval_test.go` (build tag `f8eval`). The system prompt is a short constant, the same in both arms, so the real static prefix (system prompt and tools) adds the same reused tokens to both arms.

## Result

Budget 24,576 tokens (the most common live input budget). A budget of 12,288 gives the same numbers: no turn reached the budget.

| Arm | Turns | Prompt tokens | Reused | Uncached | Reused share | Turns with a digest |
|---|---|---|---|---|---|---|
| off | 183 | 324,919 | 64,877 | 260,042 | 19% | 0 |
| on | 183 | 266,389 | 70,860 | 195,529 | 26% | 160 |

1. The digest lowers prompt tokens by 18% and uncached tokens by 25%.
2. In 9 of 183 turns the digest arm has more uncached tokens: 1,812 tokens in total.
3. The digest cannot make the cache worse, because the history without it is not append-only across turns either:
   1. In a session above 50 messages, the reload window slides by one message each turn, so the history prefix changes each turn.
   2. Below 50 messages, the topic step rewrites older history. The topic tagger gives most turns a new topic. The builder then turns the previous block into an off-topic summary, a shorter text than the stored message. Example: a stored reply "I'd rather not fire off a first email without you seeing it" goes into the next request as "I'd rather not fire I'm reaching out so Right now I can...".

## Not measured

1. Answer quality with the digest. The digest keeps every load-bearing token (its proof), and drops the rest of the older text. An answer check needs model runs on the live model server, and a measurement needs the live daemon stopped.
2. The real tokenizer. Token counts are the builder's estimate (`llm.EstimateTokens`).

## Separate finding

Without the digest, only 19% of each prompt can come from the prefix cache. The topic summaries and the sliding reload window are the cause. This is a larger cost than F8, and it is its own work item: keep older history byte-stable across turns.

## Reproduce

```bash
KOPOS_F8_STORE=<store copy> KOPOS_F8_OUT=replay.jsonl KOPOS_F8_BUDGET=24576 \
  go test -tags f8eval -run TestF8DigestReplay -count=1 ./internal/agent/
```
