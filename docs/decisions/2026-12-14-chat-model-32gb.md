# Chat model for an instance on a 32 GB Mac that other applications share

- Status: proposed (criteria and weights fixed before scoring)
- Date: 2026-12-14
- Decided by: principal (Jonathan Machen, CTO)
- Related: `docs/design/dreaming-plan.md` (F7), `docs/decisions/2026-12-09-fact-extraction-model.md`

## Question

Which chat model must a Kopos instance use on a 32 GB Apple silicon Mac that is also a person's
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
Kopos already supports as a provider. The other 7 to 9 GB models on disk (Ministral-8B,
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

Not run yet.

## Matrix

Not scored yet.

## Decision

Open.
