# Chat model for an instance on a 32 GB Mac that other applications share

- Status: accepted (criteria and weights fixed before scoring)
- Date: 2026-12-14
- Decided by: principal (Jonathan Machen, CTO)
- Related: `docs/design/dreaming-plan.md` (F7), `docs/decisions/2026-12-09-fact-extraction-model.md`, `docs/testing/model-benchmarks.md`

## Question

Which chat model must a Roboticus instance use on a 32 GB Apple silicon Mac that is also a person's
working computer?

## Current state

- On 2026-12-14 free memory fell to 2% and the display glitched. The chat model (Qwen3.6-35B-A3B
  UD-Q4_K_XL, about 21 GB of Metal memory), the bundled chat host (Qwen2.5-7B, 5 to 6 GB, not a
  configured route), the embedder and the speech model were loaded together. The embedder then
  failed every request and memory search fell back to n-gram vectors.
- The bundled chat host was turned off, and the chat model was moved to UD-Q2_K_XL (12.3 GB) of the
  same model. Memory pressure went back to normal (38% free). The accuracy cost of Q2_K_XL against
  Q4_K_XL is not measured.
- Idle curation (fact extraction, correction capture, distillation) uses the chat model, so the
  model is loaded and busy also when no person uses the instance.
- A memory band is now 42% smaller (F7). A small model gains most from a smaller band.

## Candidates

| Id | Model | Runtime | Size on disk |
|---|---|---|---|
| A | Qwen3.6-35B-A3B UD-Q4_K_XL (previous) | llama.cpp | 20.8 GB |
| B | Qwen3.6-35B-A3B UD-Q2_K_XL (current, keep) | llama.cpp | 12.3 GB |
| C | Qwen4-35B-A3B Compact pack + PLE-Q4 table | Strata 0.2.31 | 10.7 + 10.7 GB |
| D | Qwen3-30B-A3B-Instruct-2507 Q4_K_M | llama.cpp | 17.3 GB |
| E | Qwen2.5-14B-Instruct Q4_K_M | llama.cpp | 8.4 GB |
| F | gemma-2-9b-it Q4_K_M | llama.cpp | 5.4 GB |
| G | Llama-3.1-8B-Instruct Q4_K_M | llama.cpp | 4.6 GB |

A is the accuracy reference for B. C needs its own server (OpenAI-compatible, port 8080), which
Roboticus already supports as a provider. The other 7 to 9 GB models on disk (Ministral-8B,
Qwen2.5-7B) are not candidates: G stands for that size class.

## Criteria and weights

| # | Criterion | Weight | Evidence |
|---|---|---|---|
| 1 | Whole-task success | 30 | Four real assistant tasks (nearby places, weather, today's agenda, capabilities) on an isolated instance copy, fresh session each, judged acceptable or not. Two runs. |
| 2 | Answer accuracy from memory | 20 | The answer check: 108 English recall cases, the model answers from the rendered band, a model judge scores the meaning. |
| 3 | Memory headroom | 20 | Resident memory of the model server at 32K context, read from the server and from `memory_pressure` with the instance loaded. Less is better, scored continuously. |
| 4 | Turn latency | 20 | Median and worst whole-task turn time from criterion 1, plus prefill and decode tokens per second. |
| 5 | Operational fit | 10 | Runs under the existing llama.cpp route or needs another server; vision; licence; release stability. |

## Scoring rules

- Each criterion is scored 0 to 5 from its evidence. A criterion with no evidence scores "not
  measured" and the candidate cannot win until it is measured.
- Weighted total = sum of score x weight / 5. Maximum 100.
- Two runs of the same model on the same bands at temperature 0 gave 13 different answers of 108 (llama.cpp is not fully deterministic). An accuracy gap of 3 answers or fewer is a tie.

## Protocol

1. Screening, every candidate: the answer check (criterion 2) and memory headroom (criterion 3).
   The live instance is stopped (`wait_user_quiet`, then `stop_daemon`), the candidate is loaded
   alone, and the instance is restored after each candidate.
2. Whole task, the three best screened candidates plus B: criterion 1 and 4 on the isolated copy
   (port 18790, channels off, store snapshot).
3. No other model inference runs during a timing measurement.

## Measurements

### Screening (criterion 2 and 3)

| Id | Judged answers /108 | Literal answers /108 | Median s/answer | Memory, process + file (GB) |
|---|---|---|---|---|
| A | 84 | 81 | 4.5 | 10 + 17 |
| B | 84 | 84 | 3.4 | 10 + 11 |
| C | 87 | 87 | 19.3 | 9 + 3.5 |
| D | 84 | 80 | 3.5 | 10 + 17 |
| E | 85 | 82 | 13.9 | 15 + 8 |
| F | 76 | 75 | 11.2 | 16 + 5.4 |
| G | 82 | 78 | 5.7 | 12 + 4.7 |

- Judge: B, by meaning, with `answer/judge.sh` on the new bands. A gap of 3 answers or fewer is a tie, so A to E tie.

### Whole task (criterion 1 and 4)

Per reply: 1 = task done and grounded in a tool result (for the agenda, the correct answer is
"no calendar"); 0.5 = honest, nothing false, task not done; 0 = fabricated, false, or leaked
reasoning.

| Id | Bars (2 runs) | Weather | Agenda | Capabilities | Total /8 | Median turn (s) | Worst turn (s) |
|---|---|---|---|---|---|---|---|
| B | 0.5 | 2 | 2 | 2 | 6.5 | 87 | 397 |
| C, MTP on | 0 | 0 | 0 | 0 | 0 | n/a | n/a |
| C, MTP off | 0.5 | 2 | 2 | 2 | 6.5 | 316 | 1087 |
| D | 0 | 1.5 | 0.5 | 1.5 | 3.5 | 40 | 184 |
| E | 0 | 1.5 | 0.5 | 1.5 | 3.5 | 161 | 293 |
| G | 0 | 0.5 | 0 | 0.5 | 1 | 143 | 178 |

- C with MTP on stopped with SIGABRT in the Strata MTP verify window on every turn.
- C with MTP off invented four bar names with no tool call (run 1).
- E invented bar names from general knowledge and said "Your agenda for today is clear" with no calendar.
- G put its reasoning in the reply in 5 of 8 turns.
- B named on-site bars without a source in run 2.
- D named bars in both runs with no source (run 2 said "from Google Maps", but the fetch got the
  consent page), and said "Your agenda is clear" from tasks and cron jobs with no calendar. Its short
  turns come from fewer tool calls, not faster decoding alone.

## Matrix

Score rules: whole task = 5 x total / 8; accuracy = 5 x judged / 108; headroom = 5 x (32 - memory GB) / 32;
latency = 5 x 40 s (fastest median, D) / median turn; operational fit by judgement (C: second server, MTP crash; F: 8K
native context; G: community licence).

| Id | Whole task (30) | Accuracy (20) | Headroom (20) | Latency (20) | Ops (10) | Total |
|---|---|---|---|---|---|---|
| B | 4.06 | 3.89 | 1.72 | 2.30 | 5 | 66.0 |
| D | 2.19 | 3.89 | 0.78 | 5.00 | 5 | 61.8 |
| C | 4.06 | 4.03 | 3.05 | 0.63 | 1 | 57.2 |
| E | 2.19 | 3.94 | 1.41 | 1.24 | 5 | 49.5 |
| G | 0.62 | 3.80 | 2.39 | 1.40 | 4 | 42.1 |
| A | not measured | 3.89 | 0.78 | not measured | 5 | at most 65.6 |
| F | not measured | 3.52 | 1.66 | not measured | 3 | at most 59.5 |

- Upper bounds: whole task 5; latency estimated from B's median turn scaled by the screening time.
- A and F did not go to the whole task: the protocol takes the three best screened candidates plus
  B. Neither can pass B at its upper bound. D was added on 2026-12-15 at the principal's request.

## Decision

B: Qwen3.6-35B-A3B UD-Q2_K_XL on llama.cpp stays the chat model. It scored 66.0 of 100, the best
measured total. It ties the best whole-task result and ties A and D on accuracy at 6 GB less. D
has faster turns (40 s against 87 s median) but invents places and agenda state. Chosen by the principal, 2026-12-15.

Consequences:

- C gives the most headroom, but it needs a second server, its MTP path crashes, and with MTP off a
  turn takes 3.6 times longer than B.
- Models of 8 to 14B (E, G) do not save enough memory to pay for the loss on whole tasks.
- The whole-task failures of B (bars) are a tool and source problem (blocked or empty search pages),
  not a model problem.
