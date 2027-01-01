# Strata Investigation: Per-Request Reasoning and Expressiveness Controls

Issue: `#28` (`robot-accomplice/roboticus#28`)
Source reviewed: `Niko1221/Strata` (`docs/DETAILS.md`, `docs/SETTINGS.md`, `docs/LOGIT_BIAS.md`, `serve/server.py`).

## Summary

Strata provides four candidate capabilities relevant to Roboticus latency and expressiveness control. Each candidate was evaluated against portability across local and cloud providers, implementation cost, and measured Roboticus evidence.

## Decision Matrix

Weights: Portability across providers (35%), Measurable latency/UX impact (30%), Implementation simplicity (20%), Operational safety (15%).

| Candidate Feature | Portability (35%) | Impact (30%) | Simplicity (20%) | Safety (15%) | Weighted Score | Decision |
|---|---:|---:|---:|---:|---:|---|
| 1. Per-request `reasoning_effort` (`none`/`low`/`medium`/`high`) | 9 | 9 | 10 | 10 | **9.35** | **Adopt** |
| 2. Named level-to-settings dial (personality slider model) | 10 | 8 | 9 | 10 | **9.20** | **Adopt** |
| 3. Prefix reuse (`common_prefix`) | 9 | 9 | 10 | 10 | **9.35** | **Already resolved in Roboticus** |
| 4. `logit_bias` for emoji/output suppression | 2 | 4 | 3 | 6 | **3.40** | **Reject** |

## Findings per Candidate

### 1. Per-request `reasoning_effort` — **Adopt**
- **What it does:** Sends `"reasoning_effort": "none" | "low" | "medium" | "high"` on OpenAI-compatible chat completion requests. Strata maps each level to a default thinking-token cap (`none`/`minimal`: 1024, `low`: 2048, `medium`: 4096, `high`: 8192, `xhigh`/`max`: 16384) and injects template instructions.
- **Measured justification:** On 2026-12-05 at ~5 tok/s, reasoning tokens consumed 470 of 705 decode tokens (67%) on a single turn. Bounding reasoning effort per call purpose (e.g. `none`/`low` for background classifiers and routing, operator-configured default for interactive turns) cuts wasted decode time without hardcoding a single global policy.
- **Cost:** Minimal. Optional `ReasoningEffort string` field on `llm.Request` (`json:"reasoning_effort,omitempty"`), forwarded in `buildOpenAIPayload` when set and omitted when empty so existing behavior is unchanged.

### 2. Named level-to-settings dial — **Adopt (Personality Slider Design Model)**
- **What it does:** Maps one named session-level setting (for example: `terse`, `balanced`, `expressive`) to concrete request controls (concision guidance, emoji permission, reasoning effort).
- **Justification:** Keeps one operator-understandable dial per session across Telegram, Slack, Discord, and CLI instead of exposing raw sampling parameters. The operator selects the policy; Roboticus supplies the mechanism and default.
- **Cost:** Low; builds on existing per-session settings and slash/channel command dispatch.

### 3. `logit_bias` for emoji/output control — **Reject**
- **What it does:** Masks or boosts specific token IDs (`{"9419": -100}` or `[[9419, false]]`) during sampling.
- **Why rejected:** Token IDs are tokenizer-specific. Every model family (Qwen, Gemma, GLM, Nemotron, Claude, GPT) assigns different token IDs to emoji and punctuation, so maintaining token-ID tables per model is brittle and unportable. Several Strata modes (Qwen4 Compact, multi-card batch) also reject `logit_bias` with HTTP 400. Prompt-level expressiveness rules under the named level dial work across every provider.

### 4. Prefix reuse (`common_prefix`) — **Already Resolved in Roboticus**
- **What it does:** Reuses KV-cache prefix across turns when request bytes match from the front.
- **Status in Roboticus:** Already solved in Roboticus via `cache_prompt: true` on local providers, append-only system/tool prefix ordering, `wire_prefix_checked` telemetry, and commits `817bac90` (`stable-history-prefix`) and `6ad77d2a` (`preserve KV prefix`). No Strata-specific change is required.
