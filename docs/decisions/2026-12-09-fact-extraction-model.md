# Fact extraction model

- Status: accepted (principal, 2026-12-10)
- Date: 2026-12-09
- Decided by: principal (Jonathan Machen, CTO)
- Related: `docs/design/dreaming-plan.md` (phase 1, decision A, findings F1 and F9), issue #32,
  `docs/decisions/2026-12-09-memory-search.md` (decision D, candidate C6)

## Question

Phase 1 adds fact extraction to idle curation: a model reads each finished episode and its
session messages, and writes typed facts (subject, predicate, object, source episode, speaker,
validity window). Which model does this work?

## Current state (evidence for every candidate)

- Memory does not store the facts the principal states. `IngestTurn` keeps them only in
  `session_messages`, which memory search does not read (F1).
- Recall on a copy of the live store, 117 cases in five sets, search C4: 68 hits at 2,048 tokens
  and 77 at 8,192 (baseline 67 and 77). Retiring the reply rows now lowers recall from 67 to 63,
  because those rows hold stated facts that no other row holds. Extraction must recover them first.
- `knowledge_facts` holds 1 row, and it is malformed. Its insert trigger already writes
  `subject relation object` into `memory_fts`, so the keyword leg finds a fact row. The vector leg
  needs an embedding for each fact row; the table has no embedding column.
- The chat model server has one slot. After a request under 4,000 tokens, 43% of the following chat
  prompts were processed again from the start, against 15% after a large request (F9, 339 requests,
  2026-12-09). A curation request on the chat slot can cost the next chat turn about 6 s.
- The host has 32 GiB of memory. The chat model (Qwen3.6-35B-A3B, Q4_K_XL) holds about 22 GiB.
  A dedicated extraction model runs next to it, so it must fit in what is left.

## Candidates

Every candidate below is already on the host; the bake-off downloads nothing.

| ID | Candidate | Summary |
|----|-----------|---------|
| C0 | No extraction (keep current) | The baseline. Facts stay in `session_messages` and in reply rows. |
| C1 | No model: index stated sentences | Each principal message is split into sentences and stored as a fact row with its speaker and episode, with no subject or predicate. A control: it shows how much of the gain comes from indexing the principal's words at all. |
| C2 | Chat model when idle | Qwen3.6-35B-A3B on the live chat slot, only when no turn runs. No extra memory. Costs chat cache reuse (F9). |
| C3 | Qwen3-30B-A3B-Instruct-2507, Q4_K_M, dedicated | 18.6 GB. Does not fit next to the chat model on this host. |
| C4 | Qwen2.5-7B-Instruct, Q4_K_M, dedicated | 4.7 GB. |
| C5 | Meta-Llama-3.1-8B-Instruct, Q4_K_M, dedicated | 4.9 GB. |
| C6 | Ministral-8B-Instruct-2410, Q4_K_M, dedicated | 4.9 GB. |
| C7 | gemma-2-9b-it, Q4_K_M, dedicated | 5.8 GB. |
| C8 | Qwen2.5-3B-Instruct, Q4_K_M, dedicated | 1.9 GB. |

## Criteria and weights

Set 2026-12-09. The principal asked for more weight on throughput. The added points came from recall (28 to 25), schema validity (8 to 6) and effort (3 to 2); throughput went from 9 to 15. Weights sum to 100.

| Criterion | Weight | How it is measured |
|-----------|--------|--------------------|
| Recall | 25 | Hits of the 117 live cases (five sets) at 2,048 and 8,192 tokens, on a store copy after the candidate's facts are written, with search C4. Also the recall fixture in CI. |
| Fact precision | 18 | Share of extracted facts that the principal stated and that are correct, in a labelled sample of 50 facts for each candidate. A fact from assistant prose, or one not in the source, is wrong. |
| Chat cache impact (F9) | 15 | Share of chat prompts processed again from the start after an extraction request, and the added prompt time. 0 for a dedicated model. |
| Resident memory | 10 | Added peak RSS with the chat model loaded. A candidate that does not fit next to the chat model scores 0. |
| Throughput | 15 | Episodes extracted per minute, and the time to extract the full store copy. |
| Schema validity | 6 | Share of model outputs that parse to the typed fact schema with no repair. |
| Fit with the plan | 9 | Speaker, validity window and relationship rows (F5) for phase 1; seed packs and source facts for phase 2. |
| Effort | 2 | Lines, new dependencies, new failure modes. |

## Scoring rules

As in `docs/decisions/2026-12-09-memory-search.md`: scores 0 to 5, weighted total = sum of
(score x weight) / 5. Measured criteria are scored against the best candidate. For cache impact,
memory and time, lower is better.

## Bake-off protocol

1. Build one extraction harness: one prompt and one JSON schema for every model candidate, so the
   bake-off compares models, not prompts. It reads a store copy, sends each finished episode with
   its session messages to an OpenAI-compatible endpoint, and writes the facts to
   `knowledge_facts` with an embedding from the instance embedder. It records every request and
   response (exact bytes), the parse result and the time.
2. Run each dedicated candidate (C3 to C8) on its own `llama-server`, on a scratch port, next to the
   chat model. Measure its RSS.
3. For each candidate, copy the live store, extract, and run `roboticus memory recall-eval` for the five
   case sets at both budgets, with the built `kh` at the branch head. Record each run on the curve
   with the candidate's name.
4. Label 50 facts of each candidate, drawn at random, against the source messages.
5. Measure cache impact (C2 only): send extraction requests between replayed chat prompts and read
   the server's reused prompt tokens for the next chat prompt.
6. Fill the matrix, decide, and add the summary entry to `docs/architext/data/decisions.json`.

## Execution strategy depends on the host

The model is one choice; how it runs is another. The strategy is chosen from the resources of the
host, so extraction is as good as the host allows (principal, 2026-12-09). Extraction never runs
at the same time as chat inference: contention makes both slow and can fail both.

| Strategy | When | Cost |
|----------|------|------|
| Co-resident | The dedicated model fits in GPU memory next to the chat model. | Its memory, all the time. |
| Swap when idle | It does not fit. The chat model is unloaded while extraction runs, then loaded again. | The reload time, and a cold prompt cache for the next chat turn. |
| Chat model when idle (C2) | No dedicated model is better, or no memory is free. | Cache reuse of the next chat turn (F9). |

Measured on the evaluation host (32 GiB): with the chat model loaded, C4 and C5 failed with GPU
out of memory (`kIOGPUCommandBufferCallbackErrorOutOfMemory`), with no other load. So on this
host a dedicated candidate runs as "swap when idle", and the bake-off measures the swap cost. The
memory of each candidate alone is recorded, so the strategy can be chosen for other hosts.

## Open points before the run

1. C2 needs the chat model. A second copy does not fit in memory next to the live one. It is measured
   with the live instance stopped (principal, 2026-12-09).
2. C3 cannot run next to the chat model on this host. It is measured with the chat model stopped,
   and scores 0 on resident memory.
3. The vector leg reads only embedded rows. The harness embeds fact rows; the production design of
   that column is part of phase 1 item 2, not of this record.

## Measurements

Run 2026-12-09 to 2026-12-10 on the evaluation host, with no chat inference at the same time. The
daemon was stopped; the chat model was unloaded for C3 to C8 and loaded for C2. Every candidate
read the same 153 principal messages from the same store copy. Request and response bytes, parse
results and times are in the harness log of each candidate.

| | Recall 2,048 | Recall 8,192 | Precision (sample) | Units/min | Strict parse | Facts | Footprint |
|---|---|---|---|---|---|---|---|
| C0 | 68 | 77 | n/a | n/a | n/a | 0 | 0 |
| C1 | 96 | 107 | 15/50 | n/a | n/a (no schema) | n/a | 0 |
| C2 | 101 | 108 | 44/50 | 22.5 | 152/153 | 69 | 0 added |
| C3 | 89 | 100 | 13/50 | 28.1 | 152/153 | 112 | 912 MB + 18.6 GB weights |
| C4 | 94 | 105 | 7/50 | 7.2 | 43/153 | 307 | 578 MB + 4.7 GB weights |
| C5 | 86 | 94 | 5/50 | 5.5 | 138/153 | 442 | 1,174 MB + 4.9 GB weights |
| C6 | 83 | 93 | 8/50 | 5.9 | 134/153 | 290 | 1,299 MB + 4.9 GB weights |
| C7 | 89 | 101 | 17/50 | 7.6 | 89/153 | 168 | 2,381 MB + 5.8 GB weights |
| C8 | 69 | 80 | 2/14 | 72.8 | 153/153 | 14 | 415 MB + 1.9 GB weights |

- Recall is hits of the 117 cases. Footprint is `phys_footprint` of the server with three requests
  served; mapped weights are not in it, so the file size is added.
- C8 wrote 14 facts in all, so its sample is all 14.
- Most wrong facts in C3 to C8 restate assistant prose (forecasts, restaurant lists, plans the
  assistant made) as facts. Others are questions, requests, fragments, or text the principal
  pasted from the assistant. C7 mostly copies the principal's words with no pronoun resolved.
- A wrong fact can still raise recall: it holds the words a case asks for. So recall alone favours
  candidates that write many rows (C4, C5). Precision is the guard against a polluted memory.
- Cache impact of C2 (10 cycles of growing chat prompts of about 11.5k tokens): with an extraction
  request between turns, the reused tokens were the same as without (`cache_n` equal in every
  cycle), so no chat prompt was processed again from the start. Prompt time rose from a mean of
  551 ms to 866 ms, about +0.3 s per turn. A second test with interleaved arms did not reproduce
  this (see "Resolved: no added chat prompt time").
- Swap cost of C3 to C8 on this host: the chat model reloads in 17 s, and the next chat turn starts
  with a cold cache. A cold prompt of 12,523 tokens took 45.9 s after the reload. So a swap adds
  about one minute to the next reply.

## Matrix

Scored 2026-12-10 from the measurements above. Scoring per criterion:

- Recall: gain over C0 (mean of both budgets), scaled to the best gain (C2 = 5).
- Fact precision: the share correct, scaled to the best (C2 = 5). C0 writes no fact, so it writes
  no wrong fact: 5.
- Chat cache impact and resident memory: on this host, where a dedicated model does not fit next
  to the chat model (C4 and C5 failed with GPU out of memory). C6 and C7 are larger than C4, so
  they are scored as not fitting; C8 was not tried next to the chat model.
- Throughput: units per minute, scaled to the best (C8). C0 and C1 call no model: 5.
- Schema validity: strict parse share, scaled to the best. C0 and C1 write no typed fact: 0.

| Criterion | Weight | C0 | C1 | C2 | C3 | C4 | C5 | C6 | C7 | C8 |
|-----------|--------|----|----|----|----|----|----|----|----|----|
| Recall | 25 | 0 | 4.5 | 5 | 3.4 | 4.2 | 2.7 | 2.4 | 3.5 | 0.3 |
| Fact precision | 18 | 5 | 1.7 | 5 | 1.5 | 0.8 | 0.6 | 0.9 | 1.9 | 0.8 |
| Chat cache impact | 15 | 5 | 5 | 5 | 0 | 0 | 0 | 0 | 0 | 0 |
| Resident memory | 10 | 5 | 5 | 5 | 0 | 0 | 0 | 1 | 1 | 3 |
| Throughput | 15 | 5 | 5 | 1.5 | 1.9 | 0.5 | 0.4 | 0.4 | 0.5 | 5 |
| Schema validity | 6 | 0 | 0 | 5 | 5 | 1.4 | 4.5 | 4.4 | 2.9 | 5 |
| Fit with the plan | 9 | 0 | 1 | 5 | 4 | 3 | 2 | 3 | 2 | 1 |
| Effort | 2 | 5 | 4 | 4 | 1 | 2 | 2 | 2 | 2 | 2 |
| **Total** | 100 | 60 | 72 | **89** | 42 | 33 | 27 | 30 | 36 | 34 |

Total = sum of weight x score / 5.

- C0 scores 60 only on costs it does not have; it adds nothing to recall.
- C2 is first on a host where a dedicated model fits (co-resident) too: with full marks on cache
  impact and memory, C3 reaches at most 67 and C7 at most 59. The result does not depend on this host.
- C2 is last but one on throughput, but at 22.5 units a minute it extracts a day of live messages
  (about 30) in under two minutes of idle time.

## Decision

C2, the chat model when idle, is the fact extraction model. Chosen by the principal, 2026-12-10. It has the best recall, the best fact
precision by far (44 of 50 against 17 of 50 for the next), a clean schema, no added memory, and no
measured loss of chat cache reuse. The execution strategy stays a host setting: a host with free
GPU memory can run a better dedicated model co-resident when one exists.

### Resolved: no added chat prompt time

The first cache test showed +0.3 s per chat turn after an extraction request. The principal did
not accept that as a settled cost, so it was measured again on 2026-12-10, with the daemon stopped
and no other inference. One growing chat of about 12.5k to 14k tokens; each of 10 cycles sent a
chat turn after a chat turn (A), an extraction request, a chat turn after it (B), a second chat
turn (D), a two-token unrelated request, and a chat turn after that (C). Mean chat prompt time,
cycles 2 to 10: A 458.4 ms, B 458.5 ms, C 458.3 ms, D 462.2 ms. The server log shows that every B
turn was restored from the prompt cache (about 20 ms), so the test could see a slot switch.

So an extraction request adds no measurable time to the next chat turn. The first test ran its two
arms one after the other, not interleaved, so a change over time was measured as the effect of
extraction. Its cause is not known and does not affect this decision.

### Production step measured (2026-12-10)

The production step (idle curation, `RunFactExtraction`) ran on a copy of the same store with the
chosen model. The daemon was stopped, so no chat inference ran at the same time.

| Case set | Production @2048 | C2 @2048 | Production @8192 | C2 @8192 |
|---|---|---|---|---|
| plain | 18/18 | 18/18 | 18/18 | 18/18 |
| paraphrase | 50/54 | 49/54 | 53/54 | 52/54 |
| time | 7/9 | 7/9 | 8/9 | 8/9 |
| typo | 17/18 | 17/18 | 17/18 | 17/18 |
| french | 10/18 | 10/18 | 12/18 | 13/18 |
| **total** | **102/117** | **101/117** | **108/117** | **108/117** |

- 153 principal messages: 151 ok, 1 unparsed after 3 attempts, 1 not taken (an active session
  with no reply yet, as designed).
- 69 facts written; all 69 sentence rows embedded.
- The differences (+1 paraphrase, -1 french at 8192) are within one case. The production step keeps
  the bake-off result.
- The retrieval p95 of this run is not comparable: the eval ran with the daemon up.
- 11 photo messages gave no facts: the message text is a placeholder. Photo facts are added in
  later work on this branch.

### Photo facts measured (2026-12-10)

The same store copy with photo description on (curation describes each photo with the chat model,
which reads images) and the two prompt lines about photos.

| | Text only | With photos |
|---|---|---|
| photos described | 0 | 12 |
| facts written | 69 | 96 (9 from photo messages) |
| recall @2048 | 102/117 | 102/117 |
| recall @8192 | 108/117 | 106/117 |

- A real screenshot of a flight booking gave no fact before: extraction saw only the caption. With
  its description it gave four, all observed: the flight number and route, the departure and the
  arrival date and time, and that only cabin bags are booked.
- Cases that changed: lost `whale-watching/c` (both budgets), `trip-destination/c` (2048),
  `outbound-flight-time/fr` (8192); gained `spouse-name/fr` (2048).
- Cause of the losses: the photo lines in the prompt, not the added facts. The retrieved rows
  show that the lost answers were not crowded out. The facts of text messages were worded
  differently: "has done" became "completed activity", and the 13:45 flight was split into a
  departure airport and a departure time. Two more runs with the same prompt gave the same 95
  sentences and the same recall, so the model at temperature 0 is repeatable and the prompt is the
  cause. This also explains 96 facts where 69 + 9 were expected.
- Fix: a message without a photo gets the measured prompt; only a message with a described photo
  gets the photo lines.

| | Text only | Photo lines on every message | Photo lines on photo messages only |
|---|---|---|---|
| facts written | 69 | 96 | 78 (the 69 text facts, unchanged, and 9 photo facts) |
| recall @2048 | 102/117 | 102/117 | 102/117 |
| recall @8192 | 108/117 | 106/117 | 108/117 |

- Open: one photo fact names the wrong place ("Monte Tropical Garden in São Paulo"; the garden is
  in Madeira). The description reads the photo's sign but guesses its location. Photo facts carry
  observed provenance, and recall discloses it.

### Reply rows retired (2026-12-10, issue #32 item 3)

The store copy with photo lines on photo messages only, and the 11 reply rows marked stale.

| | Reply rows active | Reply rows retired |
|---|---|---|
| recall @2048 | 102/117 | 101/117 |
| recall @8192 | 108/117 | 107/117 |

- Lost: `trip-destination/fr` (2048) and `hotel-amenities/fr` (8192). The French queries reached a
  reply row that names Madeira and the jacuzzi, and did not reach the facts that hold the answer.
- Decision (principal, 2026-12-10): keep retirement in phase 1. Memory holds no assistant prose;
  the two cases come back when extraction takes facts from messages like the jacuzzi one.
- The principal stated the jacuzzi ("Could be. There's also a jacuzzi"), and extraction returned no
  fact. The message names no subject: the hotel is two messages back, outside the one-message
  context.

### Earlier principal messages as context: rejected (2026-12-10)

Each request carried up to 3 earlier principal messages, marked as context only, with a prompt
line that said so. Reply rows retired in both runs.

| | Without earlier messages | With earlier messages |
|---|---|---|
| facts written | 78 | 107 |
| recall @2048 | 101/117 | 98/117 |
| recall @8192 | 107/117 | 108/117 |

- The jacuzzi message still gave no fact, with "They have an indoor pool as well" in context. So
  the missing subject was not the cause of that miss.
- The added prompt line changed how the model worded the facts of other messages, as the photo
  lines did: the 13:45 flight was split into a time and an airport again, and facts of earlier
  messages were stated again. The change was reverted.
