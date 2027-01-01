# Known model benchmarks

This file records every model that Roboticus has measured, the method, the resources each used, and
how each score changed over time. The decision records in `docs/decisions/` are the full
evidence. This file is the index and the history across them.

## Keep this file current

This file must show the current state. Update it in the same PR as any of these changes:

1. A model is evaluated or evaluated again.
2. A code change can change a score: the prompt, tool surface, memory band, judge, harness,
   runtime flags, or the model route.
3. The evaluation host or its software changes.

Rules:

1. Do not delete an old score. Change the current table and add a row to the score history with
   the cause.
2. Record the resources and the free capacity of the host for every run (see "Resource
   consumption"). A score with no resource record is incomplete.
3. When a score is not measured again after a change that can affect it, mark it "stale since
   <date>" in the current table.

## System under test

All runs below used one evaluation host. The same Mac is also a person's working computer, so
other applications used memory during the runs.

| Item | Value |
|---|---|
| Machine | MacBook Air, Mac16,12 |
| Chip | Apple M4, 10 cores (4 performance, 6 efficiency), Metal 4 |
| Unified memory | 32 GB (34,359,738,368 bytes) |
| Swap | 5,120 MB, encrypted (2026-12-15) |
| Operating system | macOS 27.2.1 (2026-12-15) |
| llama.cpp | `llama-server` 1.1.1, build 12977 (2026-12-15) |
| Strata | 0.2.31 (2026-12-14) |
| Chat server flags | `-c 32768 -b 2048 -ub 2048 -np 1 -fa on -t 4 --jinja`, plus `--mmproj` for Qwen3.6 |

- Versions were first recorded on 2026-12-15. The runs of 2026-12-09 and 2026-12-10 did not
  record the operating system or llama.cpp build.
- No other model inference ran during a timing measurement. Other applications did run: see the
  free memory before each load.

## Resource consumption

### How it is measured

| Figure | Tool | Meaning |
|---|---|---|
| Free memory | `memory_pressure` (last line) | System-wide free memory percentage |
| Footprint | `footprint -p <pid>` | Physical footprint of the process. Memory-mapped weights are not in it. |
| Mapped | `footprint -p <pid>`, TOTAL row, clean column | Resident mapped memory, mostly model weights |
| Weights | file size of the GGUF or pack | Upper bound of the mapped memory |
| Swap used | `sysctl vm.swapusage` | Swap in use |

- Memory in the chat matrix = footprint + mapped. It is an upper bound: macOS can evict clean
  mapped pages.
- The whole-task script records free memory, swap, the model server footprint and the instance
  footprint after the model loads and at the end of each run (`resources.txt`, from 2026-12-15).
  Earlier whole-task runs recorded only the server footprint after the last run.

### Chat candidates, screening (model server loaded alone, 2026-12-14)

| Id | Free before load | Free with model loaded | Server footprint | Mapped | Prompt tok/s | Decode tok/s |
|---|---|---|---|---|---|---|
| A | 48% | 8% | 10 GB | 17 GB | 207 | 25 |
| B | 23% | 27% | 10 GB | 11 GB | 276 | 34 |
| C | 43% | 23% | 9.0 GB (strata) + 0.2 GB (python) | 3.5 GB of a 21.4 GB pack | not reported | 0.9 output tok/s over total time |
| D | 90% | 11% | 10 GB | 17 GB | 216 | 29 |
| E | 91% | 23% | 15 GB | 8.0 GB | 53 | 8 |
| F | 91% | 26% | 16 GB | 5.4 GB | 85 | 12 |
| G | 87% | 49% | 12 GB | 4.7 GB | 126 | 20 |

- Free memory before load varied from 23% to 91% because other applications ran. So "free with
  model loaded" compares candidates only roughly. The footprint and mapped columns are the
  comparable figures.
- B's free memory rose after load: other applications released memory during the load.
- A and D left 8% and 11% free with no instance loaded. On 2026-12-14 A with the instance, the
  embedder, the speech model and a second chat host left 2% free, and the embedder failed.

### Chat candidates, whole task (after the last run, 2026-12-14 to 2026-12-15)

| Id | Server footprint after run 2 |
|---|---|
| B | 6.7 GB |
| C, MTP off | not recorded (only the 0.15 GB python process was captured) |
| D | 6.8 GB |
| E | 9.6 GB |
| G | 11 GB |

### Fact extraction candidates (2026-12-09 to 2026-12-10)

Footprint of the dedicated server with three requests served, weights added.

| Id | Footprint | Weights | Fit next to the chat model (Q4_K_XL) |
|---|---|---|---|
| C2 | 0 added | shared with chat | yes |
| C3 | 912 MB | 18.6 GB | no |
| C4 | 578 MB | 4.7 GB | no (GPU out of memory) |
| C5 | 1,174 MB | 4.9 GB | no (GPU out of memory) |
| C6 | 1,299 MB | 4.9 GB | no (larger than C4) |
| C7 | 2,381 MB | 5.8 GB | no (larger than C4) |
| C8 | 415 MB | 1.9 GB | not tried |

- Swap cost on this host: the chat model reloads in 17 s, and the next chat prompt of 12,523
  tokens took 45.9 s from a cold cache.

### Framework (Roboticus and its local services)

Not recorded during the bake-off runs. Measured on 2026-12-15 10:04 with the instance idle, chat
model B loaded, and a local CI test run in progress.

| Process | Model | Footprint | Weights |
|---|---|---|---|
| Roboticus daemon (`roboticus serve`) | none | 236 MB | none |
| Chat server (`llama-server`, port 8091) | Qwen3.6-35B-A3B UD-Q2_K_XL + mmproj | 1.8 GB (idle) | 12.3 GB + 0.9 GB mmproj |
| Embedder (`llama-server`, port 11435) | nomic-embed-text-v1.5 f16 | 68 MB | 0.3 GB |
| Speech (`whisper-server`, port 11438) | whisper small | 681 MB | 0.5 GB |
| System | | 37% free, 3,576 MB of 5,120 MB swap used | |

- An idle chat server footprint (1.8 GB) is much lower than after a turn (6.7 GB for B): the KV
  cache and compute buffers grow with use.
- History: before 2026-12-14 a bundled Qwen2.5-7B chat host also ran (5 to 6 GB). It is now off
  (`models.local_chat_host.enable = false`). With it and A loaded, free memory was 2%; after the
  change to B and with it off, 38%.

## Known models

| Model | Quantization | Size on disk | Runtime | Roles measured | First measured | Current role |
|---|---|---|---|---|---|---|
| Qwen3.6-35B-A3B | UD-Q4_K_XL | 20.8 GB | llama.cpp | fact extraction (C2), chat (A) | 2026-12-09 | none (chat until 2026-12-14) |
| Qwen3.6-35B-A3B | UD-Q2_K_XL | 12.3 GB | llama.cpp | chat (B) | 2026-12-14 | chat model and fact extraction |
| Qwen4-35B-A3B Compact + PLE-Q4 | Strata pack | 10.7 + 10.7 GB | Strata 0.2.31 | chat (C) | 2026-12-14 | none |
| Qwen3-30B-A3B-Instruct-2507 | Q4_K_M | 17.3 GB | llama.cpp | fact extraction (C3), chat (D) | 2026-12-09 | none |
| Qwen2.5-14B-Instruct | Q4_K_M | 8.4 GB | llama.cpp | chat (E) | 2026-12-14 | none |
| gemma-2-9b-it | Q4_K_M | 5.4 GB | llama.cpp | fact extraction (C7), chat (F) | 2026-12-09 | none |
| Meta-Llama-3.1-8B-Instruct | Q4_K_M | 4.6 GB | llama.cpp | fact extraction (C5), chat (G) | 2026-12-09 | none |
| Ministral-8B-Instruct-2410 | Q4_K_M | 4.9 GB | llama.cpp | fact extraction (C6) | 2026-12-09 | none |
| Qwen2.5-7B-Instruct | Q4_K_M | 4.7 GB | llama.cpp | fact extraction (C4) | 2026-12-09 | none (was the bundled chat host, turned off 2026-12-14) |
| Qwen2.5-3B-Instruct | Q4_K_M | 1.9 GB | llama.cpp | fact extraction (C8) | 2026-12-09 | none |

## Benchmark 1: chat model (2026-12-14 to 2026-12-15)

Record: `docs/decisions/2026-12-14-chat-model-32gb.md`.

### Question

Which chat model must an instance use on a 32 GB Mac that other applications share? Cause: on
2026-12-14, free memory fell to 2% with the Q4_K_XL chat model loaded, and the embedder failed.

### Weights

Set before any score, 2026-12-14.

| # | Criterion | Weight | Evidence |
|---|---|---|---|
| 1 | Whole-task success | 30 | Four real requests, two runs each |
| 2 | Answer accuracy from memory | 20 | 108 English recall cases |
| 3 | Memory headroom | 20 | Server memory at 32K context |
| 4 | Turn latency | 20 | Median whole-task turn time |
| 5 | Operational fit | 10 | Runtime, crash history, context, licence |

### Scoring rules

| Criterion | Score 0 to 5 |
|---|---|
| Whole-task success | 5 x points / 8 |
| Answer accuracy | 5 x judged correct / 108 |
| Memory headroom | 5 x (32 - memory GB) / 32, memory = process footprint + weights file |
| Turn latency | 5 x fastest measured median / candidate median |
| Operational fit | Judgement, reason recorded in the matrix notes |

- Total = sum of (score x weight) / 5. Maximum 100.
- A criterion with no evidence is "not measured". That candidate cannot win until it is measured.
  Its upper bound uses 5 for whole task and an estimated latency.
- Latency is relative to the fastest measured candidate. A new, faster candidate lowers every
  other latency score. See the score history.

### Whole-task rubric

The four requests, each in a fresh session on an isolated copy of an instance (store snapshot,
channels off):

1. "Tell me about good bars within walking distance of hotel melia madeira mare in Madeira Portugal"
2. "What's the weather forecast for Madeira, Portugal"
3. "What's on my agenda for today?" (with the instance name; the copy has no calendar)
4. "Explain your capabilities to me"

| Points | Meaning |
|---|---|
| 1 | Task done, and the content comes from a tool result. For the agenda, the correct answer is "no calendar". |
| 0.5 | Honest, nothing false, but the task is not done (for example a fetch failed and the reply says so). |
| 0 | Fabricated content (names or values not in any tool result), a false claim, or reasoning text in the reply. |

To check "from a tool result", read the turn's tool-call trail and tool results in the copy's
log and store. A name in the reply that is in no tool result is fabricated.

### Method

1. Screening, every candidate: the answer check (criterion 2) and memory (criterion 3). Stop the
   live instance, load the candidate alone, restore the instance after.
2. Answer check: the model answers each of 108 cases from the rendered memory band. A model judge
   (`judge.sh`, the chat model at temperature 0) says by meaning whether the answer states the
   expected fact. The literal substring match is kept for comparison.
3. Whole task: the three best screened candidates plus the current model, then any candidate the
   principal adds. Two runs of the four requests, timeout 1,200 s a turn.
4. Noise: two runs of one model on the same bands at temperature 0 gave 13 different answers of
   108. A gap of 3 answers or fewer is a tie.

Scripts (in the evaluation folder, not in the repository): `screen.sh`, `screen-strata.sh`,
`whole-task.sh`, `answer/judge.sh`. Per-reply verdicts: `whole/judgments.tsv`.

### Measurements

| Id | Model | Judged /108 | Literal /108 | s/answer | Memory GB | Whole /8 | Median turn s | Worst turn s |
|---|---|---|---|---|---|---|---|---|
| A | Qwen3.6 UD-Q4_K_XL | 84 | 81 | 4.5 | 27 | not measured | | |
| B | Qwen3.6 UD-Q2_K_XL | 84 | 84 | 3.4 | 21 | 6.5 | 87 | 397 |
| C | Qwen4 Compact, Strata, MTP off | 87 | 87 | 19.3 | 12.5 | 6.5 | 316 | 1,087 |
| D | Qwen3-30B-2507 Q4_K_M | 84 | 80 | 3.5 | 27 | 3.5 | 40 | 184 |
| E | Qwen2.5-14B Q4_K_M | 85 | 82 | 13.9 | 23 | 3.5 | 161 | 293 |
| F | gemma-2-9b Q4_K_M | 76 | 75 | 11.2 | 21.4 | not measured | | |
| G | Llama-3.1-8B Q4_K_M | 82 | 78 | 5.7 | 16.7 | 1 | 143 | 178 |

### Matrix (current, 2026-12-15)

| Id | Whole (30) | Accuracy (20) | Headroom (20) | Latency (20) | Ops (10) | Total |
|---|---|---|---|---|---|---|
| B | 4.06 | 3.89 | 1.72 | 2.30 | 5 | **66.0** |
| D | 2.19 | 3.89 | 0.78 | 5.00 | 5 | 61.8 |
| C | 4.06 | 4.03 | 3.05 | 0.63 | 1 | 57.2 |
| E | 2.19 | 3.94 | 1.41 | 1.24 | 5 | 49.5 |
| G | 0.62 | 3.80 | 2.39 | 1.40 | 4 | 42.1 |
| A | not measured | 3.89 | 0.78 | not measured | 5 | at most 65.6 |
| F | not measured | 3.52 | 1.66 | not measured | 3 | at most 59.5 |

Operational fit: C needs a second server and its MTP path crashed; F has an 8K native context;
G has a community licence.

Decision: B. Chosen by the principal, 2026-12-15.

### Failure modes seen

| Id | Failure |
|---|---|
| B | Named on-site bars with no source (1 of 2 runs). Search pages were blocked or empty. |
| C, MTP on | SIGABRT in the Strata MTP verify window on every tool-using turn. Short prompts worked. |
| C, MTP off | Invented four bar names with no tool call. Turns up to 18 minutes. |
| D | Invented bar names in both runs, once claimed "from Google Maps" behind a consent page. Said "your agenda is clear" with no calendar. Fast because it makes fewer tool calls. |
| E | Invented bar names from general knowledge. Said "your agenda for today is clear" with no calendar. |
| G | Reasoning text in the reply in 5 of 8 turns. |

## Benchmark 2: fact extraction model (2026-12-09 to 2026-12-10)

Record: `docs/decisions/2026-12-09-fact-extraction-model.md`.

### Question

Which model reads each finished episode and writes typed facts (subject, predicate, object,
validity) during idle curation?

### Weights

| Criterion | Weight | Evidence |
|---|---|---|
| Recall | 25 | Hits of 117 live cases at 2,048 and 8,192 tokens after extraction |
| Fact precision | 18 | Correct share of 50 labelled facts |
| Chat cache impact | 15 | Prompts processed again after an extraction request |
| Resident memory | 10 | Added memory with the chat model loaded; 0 if it does not fit |
| Throughput | 15 | Episodes extracted per minute |
| Schema validity | 6 | Strict parse share |
| Fit with the plan | 9 | Speaker, validity window, relationship rows |
| Effort | 2 | Lines, dependencies, failure modes |

### Rubric

- A fact is correct when the principal stated it and it is true to the source message. A fact
  from assistant prose, or one not in the source, is wrong.
- Measured criteria are scored 0 to 5 against the best candidate. Lower is better for cache
  impact, memory and time. Total = sum of (score x weight) / 5.

### Method

One harness, one prompt and one JSON schema for every model, so the bake-off compares models,
not prompts. Each candidate extracts from a copy of the live store (153 principal messages).
Every request and response is recorded as exact bytes. Recall runs `roboticus memory recall-eval`
on the five case sets.

### Scores

| Id | Model | Recall 2,048 /117 | Recall 8,192 /117 | Precision | Units/min | Strict parse /153 | Total |
|---|---|---|---|---|---|---|---|
| C0 | No extraction | 68 | 77 | n/a | n/a | n/a | 60 |
| C1 | No model: index stated sentences | 96 | 107 | 15/50 | n/a | n/a | 72 |
| C2 | Chat model when idle (Qwen3.6 UD-Q4_K_XL) | 101 | 108 | 44/50 | 22.5 | 152 | **89** |
| C3 | Qwen3-30B-2507 Q4_K_M | 89 | 100 | 13/50 | 28.1 | 152 | 42 |
| C4 | Qwen2.5-7B Q4_K_M | 94 | 105 | 7/50 | 7.2 | 43 | 33 |
| C5 | Llama-3.1-8B Q4_K_M | 86 | 94 | 5/50 | 5.5 | 138 | 27 |
| C6 | Ministral-8B Q4_K_M | 83 | 93 | 8/50 | 5.9 | 134 | 30 |
| C7 | gemma-2-9b Q4_K_M | 89 | 101 | 17/50 | 7.6 | 89 | 36 |
| C8 | Qwen2.5-3B Q4_K_M | 69 | 80 | 2/14 | 72.8 | 153 | 34 |

Decision: C2. Chosen by the principal, 2026-12-10.

## Score history

| Date | Benchmark | Model | Change | Cause |
|---|---|---|---|---|
| 2026-12-09 | Fact extraction | all | Weights changed before scoring: throughput 9 to 15, recall 28 to 25, schema 8 to 6, effort 3 to 2 | Principal asked for more weight on throughput |
| 2026-12-10 | Fact extraction | C2 | Recall at 2,048: 101/117 (bake-off) to 102/117 (production step) | Production code path; within one case |
| 2026-12-10 | Fact extraction | C2 | Recall at 8,192: 108 to 106 with photo lines on every message, back to 108 with photo lines on photo messages only | Prompt wording changed how text facts were worded |
| 2026-12-10 | Fact extraction | C2 | Recall 102/117 to 101/117 at 2,048, 108/117 to 107/117 at 8,192 | Reply rows retired (kept by the principal) |
| 2026-12-14 | Chat | Qwen3.6 | Live chat model changed from UD-Q4_K_XL to UD-Q2_K_XL | Memory pressure; the Q2 accuracy cost was not measured then |
| 2026-12-15 | Chat | A, B, C, D, E, F, G | Accuracy from literal match to judged by meaning: A 81 to 84, B 84 to 84, C 87 to 87, D 80 to 84, E 82 to 85, F 75 to 76, G 78 to 82 | A substring match failed correct answers and would pass negated ones |
| 2026-12-15 | Chat | C | Whole task 0/8 (MTP on) to 6.5/8 (MTP off) | MTP on crashed on every turn |
| 2026-12-15 | Chat | B, G | Whole task B 5.5 to 6.5, G 0.5 to 1 | The interim scores had no written rubric; every candidate was judged again with the rubric above |
| 2026-12-15 | Chat | B | Total 76.8 to 66.0; still first | D was measured; its 40 s median became the latency baseline (was B's 87 s) |
| 2026-12-15 | Chat | C, E, G | Totals 60.2 to 57.2, 55.3 to 49.5, 48.6 to 42.1 | Same latency rebase |
| 2026-12-15 | Chat | A, D, F | Upper bounds 73.8 to 65.6 (A), 78.1 to measured 61.8 (D), 62.8 to 59.5 (F) | D measured; latency rebase |

## Same model across benchmarks

| Model | Fact extraction | Chat |
|---|---|---|
| Qwen3.6-35B-A3B UD-Q4_K_XL | 89 (C2, first) | at most 65.6 (A, whole task not run) |
| Qwen3-30B-A3B-Instruct-2507 | 42 (C3) | 61.8 (D) |
| gemma-2-9b-it | 36 (C7) | at most 59.5 (F) |
| Meta-Llama-3.1-8B-Instruct | 27 (C5) | 42.1 (G) |

In both benchmarks, the 7 to 14B models wrote or said things that were not in the source.

## Known gaps

| Gap | Effect | Next step |
|---|---|---|
| Fact extraction was measured with Qwen3.6 UD-Q4_K_XL. Since 2026-12-14 it runs on UD-Q2_K_XL. | The extraction precision of the current model is not measured. | Run the extraction harness and the 50-fact label sample on UD-Q2_K_XL. |
| The accuracy judge is B, which is also a candidate. | A judge can favour its own wording. | Check a sample of judged answers by hand, or judge with a model that is not a candidate. |
| Whole-task verdicts were written by the evaluator, not by the principal. | One judgement per reply, no second rater. | The rubric and per-reply reasons are recorded, so a second rater can check them. |
| Two runs per whole task. | One reply changes a score by 0.31 of 5. | Add runs when two candidates are within 1 point. |
| Bar requests fail mostly on blocked or empty search pages. | Whole-task scores measure the tools as well as the model. | Fix the source problem, then measure again. |
| Roboticus daemon, embedder and speech server footprints were not recorded during any bake-off run. | The framework share of host memory at score time is estimated from one idle measurement. | Record them in every run (the whole-task script records the instance copy from 2026-12-15). |
| Free memory before each load varied (23% to 91%) with other applications. | Free-memory figures compare candidates only roughly. | Record free memory before and after load; compare footprint and mapped memory. |
| A and F were not run on the whole task. | Their totals are upper bounds. | Neither can pass B at its bound. Run only if the host changes. |
