# Hyperframes Composition Brief: Roboticus

## Objective
Create a ~19s cinematic dev-tool launch trailer for Roboticus — a single Go binary that boots into a living autonomous agent runtime.

## Output
- Composition directory: `brag-output/composition/`
- Rendered video: `brag-output/brag.mp4`
- Format: landscape — 1920x1080
- Duration: ~18.5 seconds

## Source Material
- Project root: `/Users/jmachen/code/roboticus`
- Primary files read: `README.md`, `banner.txt`, `internal/api/dashboard_spa.html` (theme tokens + fonts), `tmp-dashboard-views.md`, dashboard screenshots (`shot-overview.png`, `shot-routing.png`, `shot-models-comparison.png`)
- Product name: Roboticus
- Tagline / strongest claim: "One binary. One database. One agent that remembers, reasons, and acts."
- Key UI to recreate: the dark "AI Purple" dashboard — overview metric-card grid, the model routing/candidate chain, and the 5-tier memory view; plus the ASCII robot with `◉ ◉` eyes igniting.
- Copy that must appear verbatim:
  - `$ roboticus run`
  - One binary. One database.
  - Metascore routing
  - 6 dimensions
  - 5-tier memory
  - remembers. reasons. acts.
  - ROBOTICUS / Autonomous Agent Runtime
  - Stats: 8 channels · 10 providers · 25 guards · 287 test files

## Creative Direction
- Tone preset: cinematic
- Creative direction: "a single binary boots into a living agent runtime — dev-tool launch trailer"
- Interpretation: Few scenes, big type, dramatic reveals (not quick cuts). Short declarative claims, each landing before the next. Restraint everywhere except the boot ignition and the final wordmark slam.
- Angle: Boot the binary on a dark terminal, ignite the robot's purple eyes, flood in the living dashboard, then let the product's real numbers land like trailer capabilities, closing on the README's actual thesis line.
- Hook: black terminal → `$ roboticus run` types → robot `◉ ◉` eyes ignite in ai-purple with a glow bloom.
- Outro / punchline: glowing eyes → "remembers. reasons. acts." → ROBOTICUS wordmark slam.
- Avoid: generic SaaS language, abstract filler visuals, any redesign that departs from the real dashboard palette/fonts.

## Visual Identity
- Background: `#060e20`  · Surface: `#081329`  · Border: `#38476d`
- Text: `#dee5ff`
- Accent: `#c180ff` (ai-purple) · glow `rgba(193,128,255,0.4)`
- Status: green `#22c55e`, red `#ef4444`, amber `#eab308`
- Display font: Space Grotesk (fallback sans) — headlines
- Body font: Inter (fallback sans); Mono: JetBrains Mono (fallback monospace) — terminal, candidate list, stats, data
- Visual references: ASCII robot head with `◉ ◉` eyes; dashboard sidebar + topbar; metric-card grid; mono candidate list with PRIMARY badge; memory-tier bars.

## Storyboard
Use `brag-output/brag-plan.md` as the creative contract.

Scene summary:
1. Boot/Hook — 3.0s — black terminal types `$ roboticus run`; robot eyes ignite purple; "ONLINE".
2. Online — 3.5s — dashboard sidebar+topbar shell; 6 metric cards stagger in; "One binary. One database."
3. Routing — 4.0s — Models page; mono candidate list; "PRIMARY" badge locks on row 1; "Metascore routing · 6 dimensions".
4. Memory + stats — 4.5s — 5 memory-tier bars light up one by one ("5-tier memory"); then full-screen stat barrage 8/10/25/287.
5. Outro — 3.5s — glowing eyes; "remembers. reasons. acts."; ROBOTICUS wordmark slam + "Autonomous Agent Runtime".

## Audio
- Audio role: cinematic support — low bed that builds, restrained motion-matched accents.
- Audio arc: quiet under boot → steps up on dashboard → holds under routing/memory/stats → single decisive hit on the wordmark.
- Music: `assets/music/happy-beats-business-moves-vol-12-by-ende-dot-app.mp3` (steady/clean, ~110 BPM) at volume 0.34, track-index 10, full duration.
- Music treatment: constant low bed; let the final logo bell ring over it; no ducking needed (no VO).
- Music cue guidance: preset at `assets/music/cues/happy-beats-business-moves-vol-12-by-ende-dot-app.music-cues.json`. Strong cues to use: **8.74s** (routing PRIMARY lock), **17.47s** (wordmark slam). Beat grid for sequential reveals: cards 3.27/3.82/4.39/4.91/5.34; memory tiers 10.93/11.46/12.02/12.55; stats 13.64/14.20/14.73/15.29.
- Audio-reactive treatment: subtle — robot-eye glow / dashboard accent presence may breathe with RMS/bass. No waveform/equalizer visuals. (Optional; skip if extraction unavailable — do not block render.)
- Audio-coupled moments:
  - Scene 1 — typed `$ roboticus run` → randomized keyboard keypress ticks; power-on whoosh on eye ignite.
  - Scene 2 — metric cards arriving → soft drop ticks (accent first few).
  - Scene 3 — PRIMARY lock at 8.74 → one soft impact (beat-locked).
  - Scene 4 — memory tiers → soft ticks; stat counters → sharper ticks.
  - Scene 5 — wordmark slam at 17.47 → single deep bell (beat-locked).
- SFX selection guidance: keyboard/keypress-*.wav (typing), interface/drop_001-002 (soft ticks), impact/impactSoft_medium (whoosh/lock), impact/impactBell_heavy_000 (wordmark). Match motion; restraint over density.
- SFX analysis guidance: `~/.claude/plugins/cache/brag/brag/0.1.0/skills/brag/assets/sfx/sfx-analysis.md` — prefer low HF-risk files for repeated ticks.
- Exact SFX choice: timestamps/volumes chosen against the implemented animation (see index.html audio elements).
- Audio files: copied into `brag-output/composition/assets/` (music + cues + selected sfx).

## Hyperframes Instructions
- Show real dashboard UI + real copy (done: sidebar/topbar/cards/candidate list/memory tiers).
- All text readable; cinematic holds.
- 15-25s total (≈18.5s).
- Music + SFX layer included.
- 2 strong-cue locks (8.74 routing, 17.47 wordmark); sequential beats for cards/tiers/stats.
- Run lint + validate before render.
