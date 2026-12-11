# Dreaming: durable facts

Issue #32, dreaming plan phase 2 item 1 (merge by identity), built early. Status: built, not yet measured (2026-12-10). The principal approved the class on 2026-12-10 and chose that older messages from the operator's chat count as the principal's.

## Problem

Every active semantic row decays while nothing reinforces it. The decay floor (`memory.retention.decay_floor`, default 0.1) is below the prune threshold (0.15), so every unreinforced fact is pruned in the end. At one decay step each day, a fact goes from 0.8 to pruned in about 11 months.

Some facts must not fade. Where the principal lives, who their family is, their contact details, and their standing preferences stay true until the principal says something else. A personal assistant that forgets them is not "very human" (plan section 1a).

The extracted facts on a live store show that the validity window does not separate the two kinds. Most facts with no `valid_until` are situational: "Principal ordered limpets", "Principal is currently located in Madeira". A small number are standing facts: "Ashley is the wife of Principal", "Principal lives in Switzerland", "Principal prefers to be messaged only if something new appears". To tell them apart is a judgment, so a model makes it.

## Definitions

- **Durable fact.** A fact that stays true until the principal changes it: identity, relationships, home and contact details, standing preferences and rules. A durable fact does not decay and is never pruned. It leaves the active set only when a newer fact supersedes it, or when the principal deletes it (with its session or by a command).
- **Decaying fact.** Every other fact: what happens now, plans, events, purchases, places visited. It decays as before.
- **Supersede.** A newer durable fact makes an older durable fact false ("lives in Geneva" after "lives in Lausanne"). The older row gets `memory_state = 'superseded'` and `superseded_by` = the newer row. The history stays in the store.

A refinement is not a supersession. "Lives at Avenue X, Meyrin" does not make "lives in Switzerland" false. Both stay. Two values can both be true ("has email a@x", "has email b@y"). The model decides which applies.

## Design

1. **A separate curation step, `fact_durability`.** It runs after fact extraction and entity typing, so supersession can look first at facts that share an entity. It does not change the extraction prompt, because the bake-off measured that prompt (decision A). It reads active `fact` rows with no durability decision, in batches, and asks the model to mark each sentence durable or decaying. The same step covers facts that were extracted before this change.
2. **Only the principal's facts can be durable.** The pipeline now records the authority it resolved for each stored user message in `message_authority`. A fact is eligible only when every source message has operator authority. Any other source (a peer, an outside sender, a tool, a document) makes the fact decaying, with no model call and a `not_principal` record. Text from mail or the web must not get a permanent place in memory (decision B, F6).
   - **Older messages.** Migration 210 marks the user messages stored before it as `unrecorded`. Curation decides their facts by the session scope (`telegram:<chat id>`), under the same rules an inbound message from that chat gets today (`claimFacts`, then `ResolveSecurityClaim`). So the operator's chat counts, and a mailbox never does: the unauthenticated-sender cap keeps email below operator. A scope that is not a chat connector address (API, machine sessions) does not count. Runs without that resolver (the API trigger, the CLI) leave such facts undecided for the daemon's run.
   - **A failed write.** A message stored after the migration with no record is not the principal's. A failure can only withhold durability, never grant it.
3. **Supersession at the decision.** When a fact becomes durable, the step reads up to `max_candidates` active durable facts dated no later than the new one that share a relation with it: first those that share an entity with it, then the newest. One model call asks which of them the new fact makes false. A refinement ("lives at Rue X 1, Geneva" after "lives in Switzerland") and a parallel value (a second email address) are not supersessions. Only an older fact can be superseded, so an old message read late cannot overwrite a newer truth. The older fact stays in the store as `stale`, `superseded_by` the newer one.
4. **Storage.** `semantic_memory.durability`: NULL (not decided), `durable` or `decaying`. Every decision is written to `fact_durability_log`, and every supersession call to `fact_supersession_log`, with the request, the response, the model and the outcome (Rule 13). `fact_supersession_log` is an audit table under `retention.audit_days`.
5. **Enforcement in one place.** The decay, the prune, the dedup and the embedding-based contradiction phase skip durable rows (`db.SemanticNotDurable`). The trigger `semantic_durable_retire_guard` aborts any change of an active durable row to another state, unless it is a supersession (`stale`, `superseded_by` set, reason "superseded by a newer durable fact"). A retirement path added later then fails loudly in tests, and does not retire a durable fact silently. The session delete still deletes the facts of that session: it is the principal's own act. It also undoes each supersession by a deleted fact, so the older fact is active again.
6. **Settings** in `memory.fact_durability`: `disabled`, `units_per_run` (100), `batch_size` (20), `max_tokens` (256), `max_attempts`, `max_candidates` (40). All have defaults. A request cancelled because a turn started is not an attempt.

## Out of scope, and why

- **Ranking.** Durable facts get no ranking boost. A boost changes recall, and recall changes need a measurement on a store copy. That is the next step after this one, with the recall evaluation.
- **Facts from outside sources.** Phase 2 item 2 decides how mail and web facts enter memory. Until then they cannot be durable (design point 2).
- **Principal commands** ("forget that I live in X"). The delete path exists for sessions only. A command to retire one fact is agency work (phase 3 bounds).

## Measure

1. Hand labels for the facts of the live store, written before any model run: durable or decaying. Score the step's precision and recall against them. A false durable is worse than a false decaying, because it never fades; so precision is the gate.
2. On a store copy: the recall evaluation must not lose cases.
3. Supersession: a scripted case ("lives in Lausanne", later "moved to Geneva") supersedes; a refinement and two parallel values do not.

## First measurement (2026-12-10)

A copy of the live store, 45 active facts, the hand labels written before any run, the maintenance model at temperature 0. The step ran in 14 s.

| Run | Precision | Recall | Supersessions |
|---|---|---|---|
| List of durable numbers (`{"durable":[...]}`) | 8/9 (0.89) | 8/8 | 2 |
| Same, with lodging named as decaying | 8/9 (0.89) | 8/8 | 2 |
| One label per fact (`{"1":"decaying",...}`) | 8/10 (0.80) | 8/8 | 1 |
| List, with supersession limited to a shared relation | 8/9 (0.89) | 8/8 | 0 |

The list format stays. It is more precise and takes half the time. Supersession now needs the two facts to share a relation (`knowledge_facts.relation`, case and spaces ignored). The principal chose this on 2026-12-11.

- **The false durable** in every run: "The principal is staying at the Melia Madeira Mare for the whole time." Naming lodging as decaying in the prompt did not change the decision.
- **The supersessions.** "Ashley's email address is ..." was superseded by "Ashley Machen's email address is ..." (the same value; harmless). The false durable hotel stay was superseded by "The principal lives in Switzerland". So one classification error retired a fact that was still true during the trip. Supersession makes a false durable more harmful.
- **Borderline facts:** "does not want to run themselves ragged" was durable; the scabbard fish, the travel companion and (in the list format) the rustormy belief were decaying or durable as listed in the run records.
- **After the relation rule** the hotel stay stayed active: "is staying at" and "lives in" are different relations, so the model was not asked. The cost: a change worded with another relation ("moved to" after "lives in") keeps both facts active, and recall ranks the newer one first.
