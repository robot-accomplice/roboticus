# Brag Plan: Roboticus

## What is this app?
Roboticus is an autonomous agent runtime that ships as a single Go binary backed by a single SQLite database — one process that boots, connects to your channels, loads a personality, remembers across sessions, routes across models, and acts on its own. The brag is that something this dense (5-tier memory, 6-dimension routing, 25 output guards, 8 channels, on-chain wallet) is *one binary you deploy*, not a framework you assemble.

## The angle
A dev-tool launch trailer. We boot the binary on a dark terminal, the robot's eyes ignite purple, and the living dashboard floods in. Then we let the product's own real numbers land like capabilities in a movie trailer — "metascore routing across 6 dimensions," "5-tier memory," "25 guards" — closing on the README's actual thesis line: *One agent that remembers, reasons, and acts.* Every frame is pulled from the real dashboard palette and the real README, so it reads as a frame of the product, not generic motion graphics.

## Hook (first 2-3 seconds)
Black screen in the dashboard's exact background (`#060e20`). A mono cursor blinks, then types `$ roboticus run`. On enter, the ASCII robot's eyes — `◉ ◉` — ignite in ai-purple (`#c180ff`) with a glow bloom. That single ignition earns the next 18 seconds.

## Key moments (the middle)
- **Online.** The overview dashboard materializes — the real metric-card grid (Inference Cost, Token Throughput, Cache Hit Rate, Sessions, System Health). Cards snap in. "One binary. One database."
- **Routing.** The model routing chain: a candidate list (deepseek, qwen, gpt-4o-mini, phi4…) with one row locking to PRIMARY. Label: "Metascore routing · 6 dimensions."
- **Memory + guards.** Five memory tiers light up one by one (Working · Episodic · Semantic · Procedural · Relationship), then a rapid stat barrage: 8 channels · 10 providers · 25 guards · 287 test files.

## Outro / punchline
Cut back to the robot's glowing `◉ ◉` eyes. The README's real line resolves one clause at a time: *remembers · reasons · acts.* Then the **ROBOTICUS** wordmark slams full-screen with "Autonomous Agent Runtime" beneath. Final low logo hit, fade.

## User flow worth showing
This is a runtime + dashboard, not a click-flow app. The "happy path" is **boot → online → the runtime thinking**: launch the binary (terminal) → agent comes online (overview dashboard) → it routes to the best model (routing chain) → it recalls from memory (memory tiers). The centerpiece scenes recreate the *real dashboard views* (overview grid, routing chain, memory tiers) rather than the README's marketing list.

## Tone
- Preset: cinematic
- Creative direction: "a single binary boots into a living agent runtime — dev-tool launch trailer"
- Interpretation: Few scenes, big type, dramatic reveals (not quick cuts). Short declarative claims that each land before the next begins. Restraint everywhere except the boot ignition and the final wordmark.

## Format: landscape — 1920x1080
## Duration: ~24 seconds (paced for readable holds on every key line)

## Visual identity (from the project)
- Background: `#060e20` (deep navy-black)
- Surface: `#081329` · Border: `#38476d`
- Accent: `#c180ff` (ai-purple) · accent-glow `rgba(193,128,255,0.4)`
- Text: `#dee5ff` (cool blue-white)
- Status accents (use sparingly): green `#22c55e`, red `#ef4444`, amber `#eab308`
- Display font: Space Grotesk (headline)
- Body font: Inter; Data/mono: JetBrains Mono (the data-table workhorse — use for terminal, candidate lists, stats)
- Strongest visual element: the real Roboticus SVG mascot mark (inline SVG from `internal/api/dashboard_spa.html` line 1124 — rounded chip, antenna, eyes, mouth) igniting from dim slate to ai-purple, and the dense dark dashboard metric-card grid

## Share copy (draft)
One Go binary. One SQLite file. An agent that remembers, routes across 10 models, and runs itself. Meet Roboticus. 🤖

## Audio direction
- Role: cinematic support — a low bed that builds, with restrained motion-matched accents.
- Music: a cinematic/tech bed with a slow build and a swell into the final wordmark. (No track named — Hyperframes selects; any track supports beat sync.)
- Music treatment: enter quiet under the boot, build through the dashboard reveal, hold steady under the highlights, swell on the outro wordmark, fade to silence on the last frame.
- Music cue guidance: track to be selected at composition time → detect cues with `npx hyperframes beats` (or `analyze_music_cues.py`). Target a strong cue at the eye-ignition (~1.8–2.5s) and the biggest swell on the ROBOTICUS wordmark (~16–17s). Beat-grid window for the 5 memory tiers and the 4-stat barrage (Scene 4): align accents/glows to the grid, but hold each readable label to the reading floor (~0.8s), not every beat.
- Audio-reactive treatment: subtle — let bass/RMS make the robot-eye glow and dashboard accent bloom breathe; no waveform bars.
- SFX posture: sparse, motion-matched, professional restraint. Likely: soft key ticks on the typed command, a low power-on whoosh at eye ignition, quiet data ticks as cards/stats snap in, a single low hit on the wordmark.
- Audio-coupled moments: typed `$ roboticus run`, the eye-ignition whoosh, card-by-card dashboard arrival, tier-by-tier memory light-up, stat-barrage ticks, wordmark hit.
- Restraint rule: no busy arpeggios, no constant ticking, no comedic stings. This is a serious runtime — silence and one well-placed hit beat a wall of sound.

## Storyboard

### Scene 1 — Boot / Hook — 3s
Full black `#060e20`. JetBrains Mono cursor blinks (~0.4s), then types `$ roboticus run` (~1s). On "enter," the ASCII robot head draws in and its `◉ ◉` eyes ignite ai-purple `#c180ff` with a glow bloom; a small mono tag "ONLINE" fades in under it. Hold the ignited frame.
Sequential/interaction: yes — the command types out character by character, then the eyes ignite as a distinct beat.
Audio intent: anticipation → a single decisive power-on.
Audio-coupled idea: subtle key ticks on the typed command; a low power-on whoosh on eye ignition.
Music: quiet, low bed entering.
Transition mood: dramatic (scale-up reveal) → Scene 2

### Scene 2 — Online (dashboard reveal) — 3.5s
The overview dashboard materializes in the real palette: the metric-card grid (Inference Cost (24h) · Token Throughput · Cache Hit Rate · Sessions · System Health) snaps in, cards arriving in a quick stagger with the ai-purple accent on labels. Headline over/beside it in Space Grotesk: "One binary. One database." (hold ≥1.2s).
Sequential/interaction: yes — 4–5 metric cards arrive one by one (fast stagger, then the full grid holds).
Audio intent: the system coming alive; the bed steps up.
Audio-coupled idea: quiet data ticks as each card snaps in.
Music: building.
Transition mood: dramatic wipe → Scene 3

### Scene 3 — Routing — 4s
Recreate the model routing chain: a JetBrains Mono candidate list (deepseek-v4-pro · qwen32b · gpt-4o-mini · phi4-reasoning · qwen2.5-coder …) on the dark surface. One row locks in and gets a glowing "PRIMARY" badge in `#c180ff`. Big headline: "Metascore routing." Subline (mono, smaller): "6 dimensions · efficacy · cost · speed" (hold the headline ≥1.2s).
Sequential/interaction: yes — the candidate rows are present; the PRIMARY lock animates onto one row as the key beat.
Audio intent: precision, a decisive "lock-on."
Audio-coupled idea: a single soft tick/lock sound when PRIMARY snaps onto the row.
Music: steady, confident.
Transition mood: clean dramatic wipe → Scene 4

### Scene 4 — Memory + capability barrage — 4.5s
First half (~2.5s): five memory-tier chips light up one by one — Working · Episodic · Semantic · Procedural · Relationship — under the headline "5-tier memory." Hold each chip label to the reading floor; hold the full set briefly. Second half (~2s): a rapid stat barrage of four mono counters snapping in — `8 channels` · `10 providers` · `25 guards` · `287 test files` — accent ticks per arrival.
Sequential/interaction: yes — 5 tiers reveal one by one, then 4 stat counters snap in on a beat grid (accents on the grid, labels held to the floor).
Audio intent: accumulating density — the runtime is deep.
Audio-coupled idea: per-tier soft glow ticks; sharper data ticks on the 4 stat counters.
Music: holding, tension under the barrage.
Transition mood: hard-but-smooth cut → Scene 5

### Scene 5 — Outro / wordmark — 3.5s
Cut to the robot's glowing `◉ ◉` eyes on black. The thesis line resolves one clause at a time in Space Grotesk: "remembers · reasons · acts." Then the **ROBOTICUS** wordmark slams full-screen in ai-purple with "Autonomous Agent Runtime" in mono beneath. Music swells, then fade to black.
Sequential/interaction: yes — three clauses appear one at a time, then the wordmark slams in.
Audio intent: arrival; the trailer's payoff.
Audio-coupled idea: a single low logo hit synced to the wordmark slam, on the music's biggest swell.
Music: swell to peak on the wordmark, then fade.
Transition mood: dramatic → end

**Music mood for this video:** cinematic
**Audio summary:** A low cinematic bed enters under the terminal boot, steps up as the dashboard comes alive, holds steady and tense through routing/memory/stats, and swells to a single decisive logo hit on the ROBOTICUS wordmark before fading to silence.
