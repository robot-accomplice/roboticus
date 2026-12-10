# Dreaming F2: episode summaries about content

Issue #32, dreaming plan finding F2, phase 1 item 3. Status: built and measured (2026-12-10).

## Problem

An episode summary records how a turn ran, not what it was about. On the store copy of 2026-12-09:

- 142 `episode_summary` rows: 101 active, 40 stale, 1 deduped.
- A typical row: "Goal: The ride | Outcome: conversation | Model: ... | ReactTurns: 1 |
  Quality: high | Duration: 4m43s". The goal is the first sentence of the user's message. A
  follow-up ("The ride") has no meaning without the turns before it.
- No row holds the answer, the facts stated, a commitment the agent made, or an open question.
- The summaries are in the recall band, so the mechanical text is band noise (F12).

The `session_summary` semantic row does not fill the gap. It joins the recent principal messages
of a session, up to 500 characters, with no answer and no commitments.

## What reads the current rows

| Reader | Reads | Needs |
|---|---|---|
| Recall (`retrieval_episodic.go`, `recall_memory`) | `content` | Content |
| Episode distillation | `content`, `content_json` | Learnings, fix patterns, relations, outcome patterns |
| Tool efficacy | `content_json` | Tool outcomes |
| Review count (`CountUntrustedEpisodeSummaries`) | row count | Taint mark |
| `episodeMemoryDisposition` | outcome, guard violations | Mechanics |

Only recall needs content. Every other reader needs the mechanics.

## Decisions

1. **Two records.** The post-turn step keeps writing the mechanics, under a new classification,
   `episode_mechanics`. Recall does not read it. Distillation, tool efficacy and the review count
   read it in place of `episode_summary`. A migration reclassifies the existing rows.
2. **A content summary from the model, in idle curation.** A new curation step, after fact
   extraction and entity typing, writes one `episode_summary` row for each finished turn. It uses
   the chat model when idle (decision A of the fact extraction decision) and yields to a turn as
   fact extraction does. It is a separate request: a change to the fact extraction prompt changed
   how the model worded other facts, and recall fell.
3. **One row for each turn, with its sitting as context.** The request holds the turn (the
   principal's message and the reply) and the earlier turns of the same sitting, marked as context
   only. So "The ride" becomes "Asked which ride service to use from the hotel to the airport".
   Earlier messages were rejected as context for fact extraction only because the added prompt
   line changed the fact wording. Here the request is new, so that cause does not apply. A turn
   with no content ("Thanks", "Okay") gets no row.
4. **Fields.** The model returns JSON: `request` (one line), `answer` (one line), `commitments`
   (what the agent said it will do, with a time when it gave one), `open` (questions left open).
   The facts the principal stated are not repeated: fact extraction already stores them. The row's
   `content_json` holds the ids of the facts of the same message.
5. **Searchable text.** `content` is "Asked: ... Answered: ... Committed: ... Open: ...", with
   empty parts left out. It is dated at the message, as fact rows are, so the age ranking works.
6. **Taint.** A turn that read outside-author text gets its summary row marked, as now (KOP-311).
   The request holds the reply, which can quote outside text; the mark keeps the row out of
   distillation and the review rules apply.
7. **Deletion.** The row goes with its session, as fact rows do.

## Alternatives

| | Option | Why not chosen |
|---|---|---|
| A | Heuristic summary at turn end: first line of the reply | No commitments or open questions; a follow-up still has no meaning. |
| B | Add summary fields to the fact extraction request | Every prompt change so far reworded the facts and cost recall. |
| C | One row for each sitting | One long row spends the recall budget on all turns of a sitting when one turn matches. |
| D | Summarize at turn end with the chat model | Adds model time to every turn; curation runs when idle. |

## Cost

One request for each turn with content. The fact extraction run on the store copy did 152 units
in about 19 minutes. A summary request is smaller (no photo text, a short reply), so the step
should take less time. The measurement records it.

## Measurement

On the store copy, after the F5 run:

1. Recall of the 117 cases at 2,048 and 8,192 tokens. Target: no loss.
2. New cases for what the summaries add: commitments ("What did you say you would do about the
   weather?") and earlier requests ("Did I ask you about a ride to the airport?"). The cases are
   written from the recorded sessions before the run, so the summaries cannot shape them.
3. The band noise of F12: the share of band tokens that are mechanics. Target: 0.
4. Time of the step, and the share of turns that got no row.

## Measured (2026-12-10)

Store copy f2b at 2fa240db, compared with f5c (the F5 run). Same model, same 152 units, same 78
facts in both. Scores are hits at 2,048 / 8,192 tokens.

| Measure | f5c | f2b |
|---|---|---|
| 117 cases | 101 / 108 | 102 / 107 |
| 9 episode cases (new) | 6 / 7 | 6 / 7 |
| Answer share of the band (mean of 10 runs) | 5.6% | 6.8% |
| Mechanics rows in the band | yes | 0 (moved to `episode_mechanics`) |
| Curation run time | 1,190 s | 1,397 s |

Results:

1. No loss on the 117 cases. `paraphrase` gained 1 at 2,048. `time` lost `t-plan-wednesday` at
   8,192: f5c hit it through three mechanics rows that repeated the principal's words. In f2b
   the answer is in a record and a fact, just below the band.
2. The new cases did not improve. `watch-interval` became a hit at 8,192 (the record says
   "hourly"). `linkedin-request` stopped being a hit at 8,192. The LinkedIn record is the first
   keyword match by a wide margin (bm25 -12.3, next -4.4), but the band does not hold it. The
   cause is in ranking, not in the record. It is not yet found.
3. 143 of 148 turns were sent. 62 got a record and 81 were skipped (greetings, thanks, short
   replies). The step took about 207 s, or 1.4 s per turn.
4. The first run (f2) found a defect: scheduled-task prompts are stored as user messages, and
   three got records that took band places. 2fa240db excludes sessions with no platform.

Second round (f2c at f3d8b644, same day). Two causes found and fixed:

1. Ranking (db8547ca). C3 and C4 count the vector leg in the episodic relevance, and the tier
   then blended the raw cosine in a second time. Cosines to a question are flat (0.50 to 0.58
   over all records), so the second count put vague records above the first keyword match.
2. Skips (f3d8b644). The model skipped 81 of 143 turns, about 30 of them real requests. The
   rule now skips only small talk. Sending the logged requests again with the new rule gave 23
   skips, almost all greetings, thanks and bare photos.

| Measure | f5c | f2c |
|---|---|---|
| 117 cases | 101 / 108 | 101 / 111 |
| 9 episode cases | 6 / 7 | 7 / 8 |
| Answer share of the band | 5.6% | 8.2% |
| Records written / skipped | n/a | 120 / 23 |
| Curation run time | 1,190 s | 1,864 s |

The build went live on the local instance as dev-bc6209c0 on 2026-12-10.

Open:

1. `linkedin-request` still misses at both budgets; `watch-interval` misses at 2,048.
2. A record of a follow-up does not always name what it refers to ("Asked: Sounds good but only
   message me if something new appears").
3. Tool output rows (`search_mail: 20 message(s) in INBOX...`) still take band places.

## Out of scope

- Acting on commitments and open questions (reminders, follow-ups). That is phase 3 (reflection
  and agency), which reads these rows. Phase 3 depends on phase 1 being correct first.
- Merging summaries by identity. That is phase 2 item 1, which applies to all fact rows.
