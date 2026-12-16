# Dreaming F6: every source the same

Issue #32, dreaming plan finding F6, phase 2 item 2, decision B. Status: proposed, 2026-12-16.

## Problem

Fact extraction reads only the messages of the principal. Mail, web pages and other tool results
never become facts. Their text reaches memory only as tool-event episodes: the first 150 characters
of an output. Consolidation does not promote such an episode. It holds the group in
`memory_review_queue`, and only `kopos memory review` resolves that queue.

Measured on a copy of a live store (2026-12-16):

| Item | Value |
|---|---|
| Successful tool calls from outside-author tools | 310 (274 distinct outputs) |
| Of these: mail (`search_mail`, `read_mail`, `read_inbox`) | 124 |
| Of these: web (`http_fetch`, `browser_*`) | 144 |
| Facts from these outputs | 0 |
| Review queue items | 23: 21 rejected by curation repair ("a raw episode, not a fact"), 2 pending since 2026-12-05 |
| Review queue items approved | 0 |

So the queue held only raw episodes, and none of them was worth a person's time. The facts in the
mail (a booking reference, who sent which invoice, a delivery slot) are lost.

## Decisions

1. **A tool result is a unit, as a principal message is.** Idle curation sends each successful
   result of an outside-author tool to the maintenance model and stores the facts it returns.
   "Outside-author tool" is the classification that the turn taint already uses
   (`tools.TaintsTurn`). The memory package cannot import the tools package, so the daemon passes
   the classifier in. One classification, two users.
2. **Each fact names its source in its sentence.** The stored sentence is
   `According to <source> (read with <tool>): <fact>`. The model names the source as the text names
   it ("the mail from Treasure Travel of 2026-12-05", "the page wttr.in"). The framework writes the
   frame and the tool name. The memory band shows the sentence as it is, so the model reads the
   source with the fact ("the mail from X said Y"). The memory band does not show provenance
   labels, so the source must be in the sentence.
3. **Stored text never becomes an instruction.** A source fact is data in a sentence that starts
   with "According to". Its typed row has `source_table = 'tool_calls'` and speaker
   `outside:<tool>`. The durability step therefore decides it is not the principal's
   (`FactSourceOther`): it decays, it is never durable, and it never supersedes a fact of the
   principal. A source text that tells the model to name "the principal" as the source still gets
   the framework's frame and tool name, and its typed row still says `outside`.
4. **The principal's request gives relevance.** A mailbox holds advertising and newsletters. The
   request carries the principal's message of that turn ("The principal asked: ..."). The prompt
   asks for the facts that the principal may need later (people, organizations, bookings, dates,
   times, places, amounts, references, decisions, commitments). It excludes advertising,
   newsletters, lists of search results that show only titles, navigation and error text. The prompt
   of principal messages does not change: each change of it changed how the model worded the other
   facts (F5 decision 5).
5. **Bounded cost, nothing cut in silence.** An output is split into chunks of
   `memory.source_extraction.chunk_runes` (default 6,000), at the last line break before the limit.
   Each chunk is a unit. A mailbox listing is long: on the measured store, a booking confirmation
   started at rune 153,536 of a 263,845-rune `read_inbox` result, so a single cut would lose it. A
   call sends at most `max_chunks` chunks (default 64); its record says how many chunks the output
   had. A chunk with the same text as one already extracted is not sent again: its record names the
   first one (`duplicate_of`). The step processes `units_per_run` chunks per run, yields to a turn,
   and retries with the fact extraction mechanism.
6. **The review queue keeps only what can become an instruction.** A procedure, a lesson or a
   session note made from outside text can tell a later turn what to do, so it still needs the
   operator. A promotion of tool-event episodes is data, and source extraction now stores the facts
   in it. Consolidation no longer holds such a group: it marks the members with the reason
   `outside source: facts come from source extraction`.
7. **The queue cannot fill without limit.** A pending item expires after
   `memory.review.expiry_hours` (default 168, one week): status `expired`, decided by `expiry`.
   The operator gets one notice for the items held since the last notice: how many, when they
   expire, and the command that decides them. `notified_at` records the notice, so no item is
   announced twice. When no operator channel can be reached, the curation record says so and the
   items stay unannounced, so the notice goes out when a channel works.

## Source extraction step (idle curation, after fact extraction)

1. List the tool names in `tool_calls`. Keep the names the classifier marks as outside-author.
2. Read up to `units_per_run` successful calls of those tools, oldest first, that have no successful
   record in `source_extraction_log` and fewer than `max_attempts` failed ones. With each, read the
   last principal message of its session at or before the call.
3. Split each output into chunks. If an earlier chunk has the same text (SHA-256) and a successful
   record, write a `duplicate` record that names it, and send nothing.
4. Send the request: system prompt `SourceExtractionPrompt`; user text: the call date, the tool,
   the principal's message, and the output as a block with every line prefixed `| ` (as a photo
   block), so a line of the output cannot pose as a field of the request.
5. Parse the reply with the fact parser. Each fact has the fields of a principal fact and a
   `source` field.
6. Store each fact in one transaction with its record, while the tool call still exists: the
   sentence as a `fact` semantic row (source label `outside:<tool>`), the triple as a
   `knowledge_facts` row (`source_table = 'tool_calls'`, `source_id` = the call id). The index and
   embedding backfill of the same run make it searchable as every other fact.

`source_extraction_log`: tool_call_id and chunk (primary key), session_id, tool_name, chunk_sha,
chunks (in the whole output), status (`ok`, `error`, `unparsed`, `cancelled`, `duplicate`), attempts, strict_parse,
facts_written, duplicate_of, model, request, response, error, duration_ms, updated_at.

Deleting a session deletes its tool calls. The cascade first deletes the facts from those calls
(sentence, embedding, typed row, entity rows) and their records, as it does for the facts of its
messages.

## Configuration

`memory.source_extraction`: `disabled`, `units_per_run`, `max_tokens`, `chunk_runes`,
`max_chunks`, `max_attempts`. Every key is 0 = the default. `memory.review.expiry_hours`.

## Measurement

On a copy of the live store, with the daemon stopped so that no turn shares the model server:

1. Run source extraction until no unit waits. Record units, duplicates, facts, errors and the time.
2. Recall: a new case set of questions whose answer is only in mail or web text (`recall-cases-
   sources.json`, written from the raw outputs before the run). Baseline against after.
3. No regression: the five English and French case sets, at the 2,048 and 8,192 token budgets.
4. Band size: tokens per question before and after. Source facts must not crowd out principal facts.
5. Fact precision: a hand label of a sample of source facts (worth recalling, correct, source
   correct).

Done when source recall improves, no existing set loses a case that a source fact displaced, and
the outside-author share of durable facts is 0 and reported in each curation run.

## Not in this change

- Entity typing of source facts. A contact row is a candidate that agency may reach out to. A mail
  must not add people to that list before the effect is measured, so entity typing still reads only
  the facts of the principal. The source facts keep their names in the sentence, so recall finds
  them by name.

- Facts from calendar events and Slack: the step reads them when such tools run, because the
  classifier marks them. No live store has them yet, so they are not measured.
- A model judge of fact precision. The hand label is enough for one store.
