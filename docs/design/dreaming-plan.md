# Dreaming: correction and enhancement plan

Status: proposed, 2026-12-09. Owner: Jonathan Machen, CTO.

## 1. Definition

Dreaming is three capabilities that work together:

1. **Consolidation.** The agent turns its experience into durable memory while it is idle.
2. **Inspiration.** The agent forms its own ideas, goals and questions from that experience.
3. **Agency.** The agent acts on that inspiration without explicit direction, inside policy.

## 1a. Goal

An agent that gets smarter over time and shows emergent behavior on its own initiative, inside bounds that the user defines. In short: very human.

The goal sets three tests for every phase:

- **Smarter over time.** Measure each capability as a curve over weeks, not as a single score. A change that does not move the curve is not progress.
- **Own initiative.** Behavior comes from the agent's experience, not from fixed templates. The framework supplies mechanisms. It does not write the agent's ideas.
- **User-defined bounds.** The user, not the framework, says what is acceptable. The framework enforces the bounds and records each decision against them. Fixed framework limits stay only as safety floors that no user setting can lower.

## 2. Current state

The evidence comes from a live instance: its memory database (copied, read-only) and its log, from 2026-12-05 to 2026-12-09. The memory held 394 episodic rows, 31 semantic rows, 41 procedural rows and 0 relationship rows.

| Capability | State |
|---|---|
| Consolidation | Built. Runs each hour when idle (94 runs). It stores the wrong things, so it promotes almost nothing of use. |
| Inspiration | Absent. No component forms ideas from experience. |
| Agency | Built and gated (`internal/agency`). Disabled (`[agency] enabled = false`). No decisions recorded. |

## 3. Findings: why consolidation yields so little

Each finding names its evidence. Fix numbers in section 4 refer to these findings.

**F1. Semantic "knowledge" is the agent's own reply.** `Manager` ingestion (`internal/agent/memory/manager.go`) stores the assistant reply, cut to 500 bytes, as `semantic_memory` category `knowledge` when the turn classifies as reasoning or creative. Live rows are small talk and praise that the agent wrote, for example "I can hear the dedication behind it…". No step extracts a fact. The facts the principal stated (a travel window with an end date, a return flight, a family member's address) exist only as raw user lines in episode goals and session summaries.

**F2. Episode summaries record mechanics, not content.** Of 120 `episode_summary` rows, 53 carry the learning "multi-step react loop used". The other learnings are retry labels ("search_mail: retry pattern detected (fail→success)"). `FixPatterns` is non-empty in 9 rows and `Relations` in 7. The summary keeps the user's message as `Goal`, but not the answer, the facts stated, or the commitments made.

**F3. Distillation can promote what retrieval showed, not what happened.** `EvidenceRefs` in a summary is the first three evidence items of the turn: retrieved memory and tool results. Pattern distillation promotes an evidence ref seen in 3 episodes as a `learned_fact` (`MinDistillSupport = 3`). A memory that retrieval shows often is promoted again. This is a feedback loop, and it is not learning. On this instance, distillation promoted nothing. On an earlier install it promoted 12 to 18 items in each run, mostly from evidence refs.

**F4. Promotion groups text that looks the same, not facts that are the same.** `episodicPromotion` groups 3 or more episodes with Jaccard similarity above `PromotionGroupThreshold`. Repeated small talk and clock questions group. One important statement made once never groups.

**F5. Relationships come only from `@name` mentions.** `extractEntities` (`manager_entities.go`) reads only words that start with `@`. People named in natural speech create no relationship. The table has 0 rows.

**F6. Outside-author turns are excluded, and their review queue has no consumer.** 188 of 394 episodic rows carry an outside-author mark (mail, web). Distillation skips them. Their knowledge candidates go to `memory_review_queue`. Only the `roboticus memory review` command resolves that queue. 22 items are pending since 2026-12-05, mostly tool traces. For an assistant that works from mail, most experience never reaches durable memory.

**F7. Retrieval injects counters and goal lines.** In the first three evidence items of each turn since 2026-12-07, 66 of 117 items were episodic goal lines and 51 were procedural counters ("recall_memory: 1674/1679 (100% success)"). None were semantic. This is a sample of three items per turn, not the full memory band. Section 4 measures the full band.

**F8. Digest on close is off.** `[compaction] use_digest = false`. The session digest engine is wired (`SetDigestProvider`) but does not run.

**F9. Curation shares the chat model server.** The episodic distiller sends its requests to the same single-slot server as the chat turns. On 2026-12-09 three distiller requests ran between chat turns. Whether they evict the cached chat prompt was measured twice; the second, controlled test below settles it.

Measured 2026-12-09 from the server log (339 requests). After a request under 4,000 tokens, 12 of 28 chat prompts were processed again from the start (43%). After a large request, 41 of 276 were (15%). The mean prompt time was 20.0 s against 14.2 s. The log does not say which component sent each small request; the distiller is one of several. Phase 0 step 4 adds that attribution.

Resolved 2026-12-10: an extraction request does not evict the chat prompt. A controlled test with the daemon stopped and no other inference interleaved chat turns with extraction requests on a 12.5k to 14k token chat. Mean chat prompt time: 458.4 ms after a chat turn, 458.5 ms after an extraction request; the server restored every turn after an extraction from the prompt cache. The 43% above was one uncontrolled window and does not hold (docs/decisions/2026-12-09-fact-extraction-model.md, "Resolved: no added chat prompt time"). What remains is the wait of a turn that arrives while a curation request runs on the single slot: each step yields to a turn between units, not during one. Its size is one request's duration, which the curation logs record (`duration_ms`).

**F10. The keyword search needs every word of the question.** `SanitizeFTSQuery` quotes each word, and FTS5 joins quoted words with AND. "Which region is production in" does not find "production is in eu-central-1", because "which" and "region" are not in the row. Memory search has no other leg: the vector leg was removed on 2026-11-27 (architext decision `memory-retrieval-fts-only`). So such a question finds nothing.

Measured on a copy of the live store (2026-12-09), with the live retrieval settings. 18 questions about facts the principal stated: 1 answered, and that 1 came from the working state, which is the same for every question. The facts are stored (the trip destination is in 52 episodic and 6 semantic rows). The one-word query "Madeira" finds them; "Madeira hotel", "flight number" and every natural question find nothing. Recall from a question is close to zero, so decision D is the first bake-off.

**F11. The first turn of a session can skip memory entirely.** `DecideRetrievalStrategy` returns "none" when the turn classifier says no retrieval is needed and the session has at most one turn. Live (2026-12-09): "What time is our return flight to Geneva?" was classified as a task with `retrieval_needed: false`, so the turn got no memory, and Duncan said he had no access to travel details. A new session that asks about an earlier one is the case the dreaming goal depends on.

**F12. The band that a later turn got was mostly noise (live, 2026-12-09).** The second turn asked which hotel we are in. The band was 1,924 tokens: about 400 tokens of procedural tool-success counters, many of them listed two or three times; the summary of the previous failed turn, three times; and no row that holds the hotel (stored in 5 episodic rows). The model then called `recall_memory` with "Madeira hotel accommodation" and "Madeira hotel name stay"; both failed on F10, because every word must be in one row. The model's own keyword search hits the same defect as retrieval.

**F1 confirmed by the recall fixture (2026-12-09).** Eight synthetic sessions went through `IngestTurn`, session archival and curation. The store held only the assistant replies. Three replies were "Understood.", "Okay." and "Thanks for letting me know.", so three stated facts were lost. Recall was 2 of 8, and 1 of the 2 came from the "Previously:" line, which shows the same text for every question.

## 4. Plan

The order follows dependency. Each phase ends with a measured result. Phase 3 depends on phase 2, because inspiration drawn from the current memory would draw on the agent's own replayed prose (F1, F3).

### Phase 0: Measure (first, because every later phase is judged by it)

1. Build a recall evaluation from recorded sessions. Each case is a fact the principal stated in one sitting and a question about it in a later sitting. Example: "When do we fly home?" Score whether the answer is correct and whether the fact was in the request.
2. Record the full memory band of each turn as structured state: tier, row id, score, token cost. This replaces the three-item sample of F7.
3. Extend the curation report (`consolidation_log`, `memory curation: complete`) with input counts for each phase and a reason when a phase changes nothing.
4. Measure F9: record the server's cache reuse for the first chat turn after each curation request.
5. Run the recall evaluation on a schedule against the live memory, and keep each score. The series of scores is the learning curve that the goal (section 1a) asks for.

Done when: the evaluation runs in CI against a recorded fixture, gives a baseline score, and the scheduled run records the first points of the curve.

### Phase 1: Correct what is stored (F1, F2, F3, F5)

1. Stop storing assistant replies as semantic knowledge (F1). Keep the reply in the episode, where it is context, not a fact.
2. Add fact extraction. During idle curation, a model reads each finished episode: the user's words, the agent's answer and its tool results. It writes typed facts: subject, predicate, object, source episode, the speaker, and a validity window when the fact has one ("until 2026-12-12"). Facts about named people, places and organizations also write `relationship_memory` (F5).
3. Rewrite episode summaries around content (F2): the request, the answer in one line, the facts stated, the commitments made, the open loops. Keep the mechanical fields in a separate record for diagnostics.
4. Remove `EvidenceRefs` from distillation input (F3). Retrieved memory is not new experience.
5. Capture corrections (scenario S1). When the principal corrects the agent, curation records a lesson: what the agent did, what the principal said, and what to do next time, linked to the episode. A lesson is recalled when a later turn matches the situation, not only the words. Each lesson counts how often the same class of mistake comes back.

Done when: no semantic row is assistant prose, relationship rows exist for the people the principal names, and the recall evaluation improves over the baseline.

### Phase 2: Correct how memory is curated and recalled (F4, F6, F7, F8)

1. Merge facts by identity, not by surface text (F4). A new fact with the same subject and predicate supersedes the old fact and keeps the history. An expired validity window retires the fact.
   - **Result (2026-12-14): not built.** On a store copy, 25 of 87 active facts repeated another fact, but they were a small part of the memory band. With perfect merges (16 facts retired by hand labels), the band became only 2.5% smaller (about 25 of 1,100 tokens), English recall did not improve, and one paraphrase case was lost. A model-picks prototype reached 33% to 63% merge precision. Expired validity windows: see the next result.
   - **Result (2026-12-16): expired windows do not retire facts.** Fact extraction stores `knowledge_facts.valid_until`, and no code reads it. On a store copy, 9 of 141 facts had a window, and all 9 had ended (7 fact sentences, all still active). A prototype step retired a sentence when every window on it had ended. Recall at the 2,048-token budget fell from 99/117 to 92/117 (plain, paraphrase, time and typo sets). Every lost case was a past-tense question about the trip ("what time did our flight leave Geneva", "which day did we arrive"). An ended window means that the event is past, not that the fact is false. The evidence row already shows the age of the fact and its "(until ...)" date. The extraction model also gives a window to past events that stay true ("celebrated their 15th wedding anniversary on 2026-12-11"). Copies and results: `~/.roboticus/eval/validity/`.
2. Treat every data source the same (F6, decision B). Extract facts from mail, web and tool results as from conversation, each with its source. A fact is recalled with its source ("the mail from X said Y"). Stored text never becomes an instruction. The review queue keeps only the cases where the user-defined bounds need a person. Expire queue items after a fixed time, and notify the operator once, so the queue cannot fill without limit.
   - **Result (2026-12-16): built (PR #59).** Idle curation extracts facts from outside-author tool results, each with its source. A recalled outside fact taints the turn (KOP-311) and is marked as data in the band and in the recall tools. Review items expire after `memory.review.expiry_hours`, with one notice. On a store copy (230 tool results, 490 facts), the source set went from 5/14 to 7/14 at 2,048 tokens and every other set held within one case. The first run lost 15 cases of the principal's own memory: outside rows took every place in shared search pools. Each tier now ranks its own pool and outside rows at `memory.outside_rank_weight` 0.7. Of the stored facts, 7 in 30 still repeat the principal's request, because a search page repeats its query; the prompt fix needs a new extraction run. Details: `docs/design/dreaming-f6-sources.md`.
   - **Gate before phase 3 item 2.** The review queue gets a dashboard view: each candidate with its source text and tool, and approve or reject. Today the notice names `roboticus memory review`, a CLI command. That is enough while the queue holds only instruction-capable candidates (2 pending in 11 days on the live store), but not for a principal who does not use a shell, and phase 3 adds proposals that need the same decision surface. It is its own feature PR, because it adds an API and a dashboard panel that F6 does not need to be correct.
     - **Status (2026-12-16): built (PR #61).** The dashboard Memory page has a Review Queue tab: each candidate with its source text, tool and age, and approve or reject. The same actions exist as WebSocket controls and REST routes.
3. Tune retrieval with the phase 0 measurements (F7). Keep procedural counters out of the conversational memory band unless the turn chooses tools.
   - **Result (2026-12-14).** On a store copy, 30% of the band was tool counters and learned workflows that two browse fallbacks added for any question. 34% was row header detail: rank score, source label and retrieval leg. Changes:
     1. The procedural tier matches the content words of the question (`db.ContentTerms`, the stop-word list of the memory search) and has no browse fallback. A question that names no procedure gets no procedural rows.
     2. An evidence row header keeps the tier, `canonical`, authority and age. The rank score, source label and retrieval leg stay in the retrieval trace.
   - Measured on the five English recall sets (108 cases): the band went from 1,153 to 664 tokens per question (-42%), precision went from 8.0% to 14.0%, and every recall hit was kept. Lowering the memory budget is not a substitute: at 900 tokens, episode recall fell from 7/9 to 2/9, because the budget is split per tier.
   - Answer check (the chat model answers each question from its band, temperature 0; a second model call judges whether the answer states the expected fact in any wording): 87/108 correct with the old band, 86/108 with the new band. The one lost case omitted a fact that both bands held. No answer was lost because the band lacked the fact. Matching expected words instead of meaning failed two correct answers ("Funchal" for "Madeira") and passed one negated answer ("does not have to be returned before 16:00").
4. Evaluate digest on close (F8) after phase 1. It changes the history that the prompt ledger keeps, so measure the cache effect before it is enabled.
   - **Result (2026-12-17): the digest helps the cache.** A replay of 183 stored turns through the context builder: with the digest, prompt tokens fell 18% and uncached prompt tokens fell 25%. It cost more in 9 turns (1,812 tokens in total). Without it, only 19% of each prompt is reusable, because the topic summaries rewrite older history and the 50-message reload window slides. Answer quality with the digest is not measured. Details: `docs/design/dreaming-f8-digest.md`.
5. Seed an instance with expert knowledge and lessons (scenario S3). A seed pack holds facts, lessons and procedures in the same typed form that phase 1 writes. A persona can ship a seed pack, so a new instance of that persona starts as an expert. Seeded rows carry their provenance (the pack, its version, its author) and go through the same write path as learned rows: merge by identity, supersession, decay. A learned fact or a correction from the principal supersedes a seeded one, never the other way. The existing policy document ingestion (`IngestPolicyDocument`: canonical flag, version, source label, no silent overwrite) is the base. Updating a pack writes a new version and keeps the history.
   - **A person can write a pack.** A human expert records knowledge directly, with no agent experience first: facts, rules of thumb, lessons ("when X happens, do Y, because Z"), procedures, and the questions the knowledge must answer. The format is plain text that a person can write and review in an editor (decision E). `roboticus seed check` validates a pack and shows what each entry becomes; `roboticus seed lend` loads it.
   - **A pack is lent, not merged.** Each loaded row carries the pack id, version and author. The pack can be withdrawn: `roboticus seed withdraw` removes its rows that the instance has not superseded or built on, and keeps the audit record. The same pack can be lent to many instances.
   - **A pack is checked by its own questions.** The expert writes the questions with the pack. They become recall cases, so the evaluation shows what the pack adds to an instance (S3).
   - **A pack load is previewed.** `roboticus seed lend` shows what each entry becomes and what it would supersede, and writes nothing until the principal confirms. Pack rows carry their own provenance, separate from learned rows, so `withdraw` touches only pack rows.
   - **A pack is trusted at the level of its author.** A pack from the operator is principal knowledge. A pack from anyone else is an outside source (decision B): its rows are facts with a source, never instructions.
   - **Status (2026-12-17): built (PR #62) and measured (`docs/design/dreaming-s3-p3-eval.md`).** Packs are YAML (decision record `docs/decisions/2026-12-16-seed-pack-format.md`). `roboticus seed check|lend|withdraw|list` exist. On a 12-question pack (8 facts, 2 lessons, 2 procedures): fresh store went `0/12 -> 12/12` (avg 363 tokens), local override won over v2 lend (`skip_local_wins=1`) and survived `withdraw` (`0/12` pack recall after withdraw), and a 117 MB live store copy went `0/12 -> 12/12` with zero regression on personal recall (`16/18` plain cases before and after). Measurement caught and fixed a missing procedural-steps retrieval path (`writeProceduralNamedSteps`).

Done when: the recall evaluation passes its target, and the outside-author share of durable facts is reported in each curation run.

### Phase 3: Inspiration and agency

1. Add a reflection pass to idle curation. It reads recent episodes, facts and open loops, and writes candidate ideas. Each idea carries its evidence (the episodes and facts it came from) and a proposed next step.
2. Feed the ideas to the agency service as a new candidate provider. The existing policy classifies them. Start with `propose_only`: the agent tells the principal what it thought of and why.
   - **Status (2026-12-17): items 1 and 2 built (PR #63) and measured on a live store copy (`docs/design/dreaming-s3-p3-eval.md`).** The reflection pass runs in idle curation, keeps only ideas that cite evidence from its input, and limits are `memory.inspiration` keys. Ideas reach agency as `propose_idea`, which has no executor, so policy can only propose them. On a live store copy against `qwen3-30b-a3b`, Pass 1 took 20.7s (3/3 grounded ideas, 100% valid evidence refs); after rejecting one idea with a reason, Pass 2 took 21.5s and pivoted away from the rejected idea. Measurement caught and fixed reworded-`next_step` duplicate inserts (`inspirationDedupHash` now keys on normalized title). Live acceptance-rate curve awaits enabling `[agency]` on the live instance.
3. Let the agent message an authority-bearing user at its own discretion with a proposed action it generated. Nobody has to ask first. The bounds (item 4) decide which users, which channels, how often, and the quiet hours. Each message carries the proposal, the evidence for it, and a one-step way to accept or reject it.
   - **Status (2026-12-17): built, not measured.** After each agency cycle, the daemon sends each newly proposed idea to the operator routes (`security.operator_sender_ids`): the idea, why, the next step, the evidence count, and `/accept <id>` or `/reject <id> <reason>`. `agency.outreach` sets the bounds: `enabled` (off by default), `max_per_day`, `min_interval_minutes` and `platforms`; `agency.quiet_hours_start/end` are now validated and enforced. Each send, hold and failure is a row in `agency_outreach` with its reason, and an idea is sent once. Widening any of these bounds needs the authority confirmation. The dashboard agency panel edits them.
4. Let the principal define the bounds of acceptable action as data: which kinds of action the agent may take alone, which need a confirmation, and which are never allowed. The agency policy enforces these bounds. The current fixed read-only limit becomes the default, and the safety floors stay fixed. The bounds, cooldowns, quiet hours and a pause switch that stops all unasked actions are set in the dashboard settings and the questionnaire, never only by editing the config file.
   - **Status (2026-12-17): bounds and pause built.** The `agency_bounds` table holds one posture for each questionnaire scenario (`never`, `confirm`, `propose_only`, or `alone`, which leaves the base policy). The agency service reads the bounds on each cycle and the daemon reads them again before it executes a decision. Bounds only tighten. The safety-floor scenario matches candidates by their financial, credential and destructive flags, so its `never` answer blocks them in any action class. `agency.paused` stops each cycle before any provider runs and records the outcome `paused`; the dashboard agency panel has the switch, and resuming needs the authority confirmation. Quiet hours are enforced and editable with item 3. Cooldown editing is not built: `decision_cooldown_minutes` controls audit volume, not what the agent may do, so it stays a config key.
5. Set the bounds with an agency questionnaire (decision C). The questionnaire is a set of representative scenarios. For example: "A restaurant you booked cancels. Rebook alone, propose a new booking, or only tell me?" Each answer becomes a policy entry. The questionnaire runs as an initialization wizard for agency, and the principal can run it again at any time. A later rule stated in conversation becomes a policy entry only after the principal confirms it.
   - **Status (2026-12-17): questionnaire and conversational rules built.** The Agents page, Agency tab, shows the five scenarios and saves each answer as a bound. The same tab lists pending ideas with their evidence, accept and reject buttons, and the acceptance rate (the second curve); each decision writes an `agency_decisions` row. Idle curation (`phaseAgencyRuleExtraction`) scans recent principal messages for standing agency rules, validates them against Decision C safety floors, and records pending proposals in `agency_rule_proposals` (migration 219). A proposal writes to `agency_bounds` with `source = "conversation"` only after explicit operator confirmation via `/confirm-rule` / `/decline-rule` or the `agency.rule.answer` WebSocket control.
6. Widen what the agent does alone only inside those bounds, and only when the principal accepts its proposals. The acceptance rate is a second curve: it shows whether the initiative gets better over time.
   - **Status (2026-12-17): built, not measured.** The principal decided that authority widens only after the principal accepts the agent's request, never at a threshold alone. Before this item, a `requires_confirmation` decision had no confirm path, so it never ran and no acceptance rate existed. Changes:
     1. The principal confirms or declines a waiting decision with `/confirm` and `/decline` in chat or on the Agency tab. The answer goes in `agency_decisions.confirmation` (migration 218). A confirmed decision runs once, after a re-check against the current config and bounds that still refuses a block, a `propose_only` answer and a class with no executor.
     2. `agency.earned_autonomy` (off by default) sets the minimum answers, the minimum share of confirmations and the window. When one action class passes them, the agent records a request in `agency_grant_requests` and sends it through the outreach bounds. It does not ask again while a request is open, or inside the window after a denial or a revoke.
     3. Only the principal's `/grant` (or the dashboard Grant button) writes a bound with posture `granted` for that class. The grant lifts only a confirmation that the autonomy level asked for. Sensitive flags and any stricter bound still win. The questionnaire never writes `granted`. The Agency tab revokes a grant.
     Not measured: the live instance has no confirmed decisions yet.
7. Record every idea, decision and outcome in `agency_decisions` (audit) and feed the outcome back into memory. An idea the principal rejects lowers the weight of its pattern.
   - **Status (2026-12-17): built, not measured.** Each idea reaches `agency_decisions` when the agency service proposes it, and again when the principal accepts or rejects it. The dashboard proposal card takes an optional reason, stored on the idea (`inspiration_ideas.decision_reason`, migration 216). The reflection pass reads the newest decided ideas (`memory.inspiration.past_proposals`, default 10) as a Past Proposals section with outcome and reason, and the prompt tells the model not to propose an idea like a rejected one or repeat an accepted one. Past proposals are context, not evidence. Whether this raises the acceptance rate is not measured: the live instance has no decided ideas yet.

Done when: the agent makes proposals that cite their evidence, and the acceptance rate is measured.

### Acceptance scenarios

The plan is done when these scenarios play out, first as scripted tests and then on the live instance. Each has a measure that the phase 0 records can compute.

- **S1. Learn from a correction.** The agent makes a mistake. The principal corrects it. The agent records the lesson, and later it does not repeat the mistake, or repeats it less often. Measure: for each recorded lesson, the rate of the same class of mistake before and after it. Phases 1 (item 5) and 2 supply it.
- **S2. Anticipate or suggest.** From context and what it has learned, the agent anticipates a need of the principal, or makes a new suggestion from patterns in its experience. It then takes the action, or proposes it, as the bounds allow. Measure: proposals made, the evidence each cites, and the acceptance rate (the second curve). Phase 3 supplies it.
- **S3. Start as an expert.** A pack can come from an agent's learning or from a human expert who wrote it. A new instance seeded from a persona pack answers the questions of that pack's domain from the first turn. Measure: the recall evaluation on the pack's own question set, on the first day and over the following weeks. The curve must start higher than an unseeded instance, and learned corrections must still win over seeded rows. Phase 2 (item 5) supplies it.

## 5. Rules for all phases

- Fixes are model-agnostic. No change tunes for one model.
- Every new step records enough state to find the cause of its failures: inputs, outputs, and the reason when it does nothing.
- Every curation step that calls a model runs only when the instance is idle, and its cost is reported.
- No phase removes a capability before its replacement measures as better.

## 6. Open decisions

Each technology or architecture decision below is made with a decision matrix and recorded in `docs/decisions/` (see its README): the candidates, the criteria and weights, the scores with their evidence, and the rationale. Decisions A, D and E are bake-offs of this kind: at least three candidates each, and five or more where the choice allows it.

- **A. Fact extraction model. Decided (2026-12-09): a bake-off.** Candidates include the chat model when idle and smaller dedicated models. The phase 0 recall evaluation and the F9 cache measurement are the scoring; cost and memory are reported for each candidate.
- **B. Outside-author facts. Decided (2026-12-09): mail is a data source like any other.** Facts from mail are extracted and stored with their source, the same as facts from any other source. No source is excluded from consolidation because of its kind. The defence against injected instructions stays where it is for every source: stored text is data, never an instruction.
- **C. Form of the user-defined bounds. Decided (2026-12-09): an agency questionnaire.** A set of representative scenarios, run as an initialization wizard for agency, sets the bounds. Each answer becomes a policy entry that the engine enforces. The principal can run the wizard again. A rule stated later in conversation becomes a policy entry only after the principal confirms it. Safety floors stay fixed whatever the answers are.
- **D. Keyword search. Decided (2026-12-09) and closed (2026-12-17): C4.** An any-term BM25 keyword leg and an exact cosine vector leg, merged by reciprocal rank fusion; the vector leg runs on an embedded DuckDB index next to the row store (C10). Recall on the bake-off cases went from 17 of 117 (FTS5 only) to 67 of 117. Built, and recorded in architext as `memory-search-hybrid-duckdb-vectors`. Still open: release binaries are built with cgo off, so they use the slower row-store vector leg (the same time at today's corpus, slower past about 3,500 rows). The bake-off record is `docs/decisions/2026-12-09-memory-search.md`.
- **E. Seed pack format. Decided (2026-12-16): structured YAML (`.yaml`).** A format a person writes and reviews in an editor, and the engine validates. Candidates (Markdown with front matter, structured YAML, TOML, JSON, and a guided interview) were scored in `docs/decisions/2026-12-16-seed-pack-format.md`; structured YAML won for non-programmer readability, actionable validation, clean diffs, and exact typed mapping to facts, lessons, procedures, and recall questions.
