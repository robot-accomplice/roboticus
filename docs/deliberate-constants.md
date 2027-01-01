# Deliberate Constants Registry

This is the audit trail for the project's **no-hardcoding** rule: *every runtime/tuning
value is configuration-driven unless it is a single value that would never ever change.*

A constant kept out of config is a **recorded decision**, not an unexamined literal. Each
row below names a value we have consciously decided will not change, with the reason it
clears the "never ever changes" bar. Add a row whenever a no-hardcoding review lands on
"keep it"; do **not** add values that are merely "not dynamic yet" — those should be
config-driven (e.g. the chat sidecar's `ctx_size`/`batch_size`/`ubatch_size`/`gpu_layers`
were config-driven via `models.local_chat_host.*`, so they are intentionally absent here).

A "centrally-defined default constant that backs a `0=AUTO` config knob" is **not** a
registry entry — it is config-driven (the operator can override it). The registry is only
for values with **no** override path.

| Constant | Location | Value | Why it will never change |
| --- | --- | --- | --- |
| `SidecarChatSlots` | `internal/llm` | `1` | The bundled chat host runs **serial** (one inference at a time): compute, not RAM, is the local bottleneck, so RAM-tiered parallel slots were deliberately removed and must not be re-added. Concurrent turns queue client-side via the provider's `MaxConcurrency`. A second slot would multiply the KV-cache footprint for no throughput gain on a single CPU/GPU-bound local model. |
| `maxSSERedirects` | `internal/mcp` | `10` | It restates net/http's built-in redirect limit, which a custom `CheckRedirect` replaces. It is the standard library's value, not a Roboticus tunable; a different value would only change how a misbehaving MCP server fails. |

## How to add an entry

When a no-hardcoding review decides a value stays a constant, add a row with: the symbol
name, its package/file, the value, and a one-to-two-sentence justification framed in terms
of *why it can never sensibly differ per host, model, or deployment*. If you cannot justify
it at that bar, config-drive it instead.
