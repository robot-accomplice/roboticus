# Dreaming: capture corrections (S1)

Dreaming plan phase 1 item 5, scenario S1. Status: built, measured on a store copy (2026-12-11). The principal chose the detector with a confirming call and the repeat decision by the model on 2026-12-11.

## Problem

When the principal corrects the agent, the correction lives only in the session history. A later session does not see it, so the agent can make the same mistake again. Scenario S1 asks that the agent records a lesson from each correction and makes that class of mistake less often afterwards.

## Definitions

- **Correction.** A principal message that says or shows that the assistant's previous reply or action was wrong, unwanted or incomplete, or challenges it ("are you sure...?", "you said...").
- **Not a correction.** An answer to the assistant's question, new information with no complaint, a new request, the same request again with no complaint, thanks, small talk, or the principal correcting their own words.
- **Lesson.** What the assistant did wrong, the principal's words that said so, the situation in which it applies again, and what to do next time, linked to the message and its session.
- **Repeat.** A later correction whose lesson is the same as an earlier one. The count of repeats per lesson is the S1 measure.

## Design

1. **A separate curation step, `correction_capture`.** It runs after `fact_durability`. Its unit is one principal message that has an assistant reply before it in the same session, at most `reply_window_minutes` earlier, with up to `context_messages` earlier messages of that window for context, each cut to `context_runes`.
2. **Only the principal's messages.** The same authority rule as durable facts (`message_authority`, then the session scope for `unrecorded` messages). A lesson changes how the agent behaves, so text from mail, the web or a peer must not write one. Any other message gets a `not_principal` record and no model call.
3. **An echo check in code.** A message of at least `echo_min_chars` that is contained in the assistant reply before it is a paste back, not a correction. It gets an `echo` record and no model call. Shorter messages ("No", "OK") occur inside most replies by chance.
4. **Detect: the model names the act, code decides.** The model returns the act of the message first: `says assistant wrong`, `answers`, `new information`, `own words`, `request` or `other` (prompt v5). Code goes on only for `says assistant wrong`, and only when the quote is in the message (case and spaces ignored).
5. **Confirm: a second call on each detection.** A yes-or-no prompt (v3) must also find a correction. It runs only on detections, about a quarter of the messages.
6. **Repeat: the model picks.** The step shows the new lesson and up to `max_candidates` earlier lessons, newest first, and asks which one it repeats. A repeat takes the group of the lesson it repeats. The S1 measure is the number of lessons in each group over time.
7. **Storage.** `lesson_memory` holds one row per lesson. `correction_log` holds one row per checked message: status, act, reason, attempts, model, the exact request and response of each call, the error, the duration and the lesson it wrote (Rule 13). Both go with their session when it is deleted.
8. **Settings** in `memory.correction_capture`: `disabled`, `units_per_run`, `max_tokens`, `max_attempts`, `reply_window_minutes`, `context_messages`, `context_runes`, `echo_min_chars`, `max_candidates`. All have defaults. A request cancelled because a turn started is not an attempt.

## Lesson identity (measured 2026-12-11)

The model's class field does not count repeats. On the labeled set it gave two generic classes ("Failed to execute requested action", "Provided incorrect information") for nine labeled classes. On the 18 true detections of v5 (9 labeled classes, 16 pairs that share a class), grouped in time order:

| Method | Groups | Grouped pairs right | Same-class pairs found |
|---|---|---|---|
| Embedding of the class text, any threshold | 1 to 2 | 11/76 at best | 11/16 |
| Embedding of situation and lesson, 0.85 | 8 | 9/23 | 9/16 |
| Embedding of the mistake line, 0.83 | 5 | 11/68 | 11/16 |
| The model picks the earlier lesson it repeats | 9 | 11/17 | 11/16 |

The embedder puts all lessons between 0.75 and 0.88, so no threshold separates them. The model's merges are mostly near misses ("asks for review when told to act" with "did not do the requested action"). A fixed class list was not chosen: it would fit this store only, and the measure would use the same labels.

## Out of scope, and why

- **Ranking repeat candidates by embedding.** The live store has fewer than 20 lessons, so the newest `max_candidates` (40) are all of them. When a run cuts the list, the step records it in the curation note, and ranking becomes the next change to this step.

## Measure

1. Hand labels for the principal turns of a store copy, written before any model run (`corrections-labels.json`, 20 corrections). Score precision and recall of the detector. A false lesson changes behaviour, so precision is the gate.
2. Lesson identity: how many distinct lessons each labeled class gets, and how many labeled classes share one lesson.

## Detector measurements (2026-12-10 and 2026-12-11)

114 scored principal turns of a store copy, the maintenance model at temperature 0. Label 2c13a016 ("It's scabbard fish", after the assistant called escado "escalope") was changed to a correction on 2026-12-11 by the principal; the table is scored with the changed label.

| Run | Precision | Recall | TP | FP |
|---|---|---|---|---|
| v1: correction yes or no, with the assistant reply after | 43% | 85% | 17 | 23 |
| v2: v1 reworded (judge only the principal's words; "asks the same thing again" is not a correction) | 35% | 85% | 17 | 31 |
| v3: no reply after, exact quote required | 67% | 80% | 16 | 8 |
| v4: v3, but the model names the act first and code decides | 65% | 85% | 17 | 9 |
| v1 detection, unless v4 names another act (two calls) | 76% | 80% | 16 | 5 |
| v3 detection, unless v4 names another act (two calls) | 79% | 75% | 15 | 4 |

| v5: v4, plus an "own words" act, rules for guesses and reminders, and an echo check in code | 64% | 90% | 18 | 10 |
| v5 detection, confirmed by v3 (second call only on a detection) | 79% | 75% | 15 | 4 |
| v5 detection, confirmed by v1 | 75% | 75% | 15 | 5 |

v4 has the recall of v1 and v2 at close to the precision of v3, with one call. A confirming call runs only on a detection (about a quarter of the messages), so it costs about 1.3 calls a message, not 2. It adds 10 to 15 points of precision and loses 2 to 3 corrections. With 20 labeled corrections, one detection moves recall by 5 points, so a difference of one or two detections is within noise. v4 still misses 19caf4a8, cbdf1fb2 and f20507a8. Its false positives are again mostly new information read as a complaint about an assumption of the assistant ("the assistant incorrectly assumed ...").

## Built step on the store copy (2026-12-11)

The built step (`factproto -mode corrections`) on a fresh copy of the labeled store, the maintenance model at temperature 0, scored with the same labels: precision 82% (14 right, 3 wrong), recall 70%. The shell measurement of the same design gave 79% and 75% (15 right, 4 wrong): one detection each way, within noise. The run checked 153 messages in 559 s: 28 not the principal's, 14 with no reply in the window, 111 sent to the model. It wrote 21 lessons in 12 groups. Of the 6 missed corrections, the confirming call rejected 3 that the detector found ("No you email as yourself on my behalf" among them), the detector named 2 as another act, and 1 ("I told you about our Madeira trip") came from an API session: the authority rule does not count an API scope as the principal, by design (as for durable facts). The shell measurement did not apply that rule.

## Recall (2026-12-11)

Lessons reach the turn as one block in the prompt's fixed head, after the tool catalog. Chosen by the principal, 2026-12-11, from three options:

| | A. All lessons in the fixed head | B. Match by situation per turn | C. A lesson lookup tool |
|---|---|---|---|
| Recall | Every lesson on every operator turn | Weak: in 6 of 21 cases the principal's last message does not name the situation ("Please", "No", a photo) | Only when the agent thinks to look |
| Cost | ~400 tokens for 12 groups; the prompt is re-read only when curation changes a lesson | No added cache cost (the memory band already changes per turn) | One tool call per lookup |
| Measurable now | Yes, by the live repeat rate | Needs hand labels of which turns each lesson applies to | Same as B |

1. The block holds the newest lesson of each group, with its repeat count, the most repeated group first. The newest wording replaces the older ones.
2. Only operator turns carry it. The pipeline sets it on every turn, empty on other turns, so the block never outlives its turn and the head does not change with the retrieval strategy.
3. `memory.correction_capture.recall_tokens` caps the block (default 600). Groups over the cap are dropped, the least repeated first.
4. The prompt ledger counts the block as fixed head: a changed lesson rebuilds the request once, and every other turn extends the previous request.
5. The trace annotation `lessons.recalled` records the lesson ids, the tokens and the dropped groups of each turn. A repeated mistake can then be traced to "not shown" or "shown and not followed".

B becomes the next change when the cap starts to drop groups (`dropped` > 0 on the trace). Its evaluation will use the lessons and turns that A collects.
6. The block is labelled as notes, not instructions: the lesson fields are model text written from a correction and the reply before it, and that reply can quote outside content. A lesson never grants a permission, names a new recipient or overrides the system prompt. Operator review before a lesson goes active is an open option.
