# Part 6: The camera_capture Agent Tool

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax.

**Goal:** The agent can take a still photo when the user asks it to, and only then. No always-on video, no periodic stills.

**Architecture:** `internal/camera` already has a `Service` over a `Provider` interface with two real implementations (`FFmpegAVFoundationProvider`, `ImageSnapProvider`) and is reachable today only from `cmd/media`. This part wraps it in a `camera_capture` agent tool. "On user direction" becomes STRUCTURAL rather than a policy the model must remember: the model calls the tool because the user asked, and it is an ordinary approval-gated tool -- there is no capture path that runs without a tool call. The captured frame enters the model context as an `llm.ContentPart`, the same representation `mediaingress.Prepare` produces, so a photo the agent took and a photo the user sent are the same kind of thing downstream.

**Tech Stack:** Go 1.26, `internal/camera`, the agent `Tool` interface (`internal/agent/tools/tool.go:12`), `internal/mediaingress` for the ContentPart shape.

**Depends on:** nothing in Parts 1-5 strictly; can be built independently. Part 3's ffmpeg decoupling improves the camera provider's failure message but is not required.

## Global Constraints

- Gate: `just lint && go test -timeout 20m ./...`. Count issues with `--max-same-issues=0`.
- Architext-with-the-change hook. `architext validate .`; never `doctor --yes` alongside an edit.
- No `time.Sleep` in tests. No em-dashes in Go comments. No unfinished markers. Non-test files under 500 lines. Every exported symbol referenced. Truncate with `textutil.TruncateBytes`.
- **Approval-gated like any other tool.** The tool declares its risk so the existing approval machinery gates it; camera capture is not special-cased. "On user direction only" is achieved by there being NO other capture path, not by a guard the tool enforces itself.
- The tool must FAIL LOUD: no camera, no provider, a capture error -- each returns a clear tool error, never a fabricated or empty frame.

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/agent/tools/camera_capture.go` (create) | The `camera_capture` tool wrapping `camera.Service` |
| `internal/agent/tools/camera_capture_test.go` (create) | Capture success, no-camera failure, ContentPart shape |
| `internal/agent/tools/registry` wiring (modify) | Register the tool where tools are registered |
| `internal/core/config_*.go` (modify, if needed) | Gate the tool on a `[camera]`/existing camera enable flag |

---

### Task 1: the tool

**Files:** Create `internal/agent/tools/camera_capture.go`, `internal/agent/tools/camera_capture_test.go`

**Interfaces:**
- Consumes: `camera.Service` (`internal/camera/service.go:17`), `camera.CaptureRequest`, the `Tool` interface (`internal/agent/tools/tool.go:12`: `Name()`, `Execute(ctx, params, *Context) (*Result, error)`)
- Produces: `type CameraCaptureTool`, satisfying `Tool`; `func NewCameraCaptureTool(svc *camera.Service) *CameraCaptureTool`

- [ ] **Step 1: read an existing tool** end to end (`internal/agent/tools/browser_read_text.go` is a good small example) to match the `Name`/schema/`Execute`/`Result` conventions, and read how a tool returns an `llm.ContentPart` image (the browser and mediaingress paths do this). Note the exact `Result` shape.
- [ ] **Step 2: failing tests** against a fake `camera.Provider`: (a) `Execute` with a valid request returns a `Result` carrying the frame as an image `llm.ContentPart`, the same shape `mediaingress.Prepare` produces for a user-sent image; (b) no camera / provider error returns a clear tool error, never an empty frame (fail loud); (c) `Name()` is `camera_capture` and the schema documents the optional device/params. Run RED.
- [ ] **Step 3: implement** by delegating to `camera.Service.Capture` and converting the `camera.Frame` to an image `ContentPart`. Reuse the existing frame-to-ContentPart conversion rather than writing a second one; if none is exported, factor the one in `mediaingress`/`cmd/media` so both call it (DRY -- do not duplicate the base64/mime logic).
- [ ] **Step 4: green, commit** `feat(tools): camera_capture lets the agent take a photo on request`.

---

### Task 2: registration, gating, approval

**Files:** Modify the tool registry wiring and, if camera has an enable flag, gate on it.

- [ ] **Step 1: failing test.** The tool is registered and discoverable in the tool set when camera is enabled, and absent when disabled -- so "on user direction only" holds structurally (no tool, no capture). Assert its declared risk routes it through approval like other state-touching tools. Run RED.
- [ ] **Step 2: implement** registration following the existing pattern (read how a comparable tool is registered and gated -- do not invent a parallel registration path). Wire `camera.Service` from the daemon's existing camera provider construction (`cmd/media/camera.go` shows the provider wiring to reuse).
- [ ] **Step 3: green, commit** with Architext (a new tool is a capability/trust-boundary fact): `feat(tools): register camera_capture, gated and approval-routed`.

---

### Task 3: full gate

- [ ] `just lint && go test -timeout 20m ./...` exit 0.
- [ ] Confirm there is NO capture path outside the tool: `grep -rn "camera.Service\|\.Capture(" internal/ cmd/` -- every runtime caller is the tool or the `cmd/media` CLI, none is an always-on loop.
- [ ] `TestSlopAudit_NoDeadExportedSymbols` green.
- [ ] Slop gates green; convert em-dashes rather than baselining.
- [ ] Commit fixes.

---

## Self-Review

Covers spec Part 6 (the camera tool). "On user direction only" is structural (Task 2's grep proves no non-tool capture path) rather than a guard, which is the spec's intent. Fail-loud is asserted (Task 1b). DRY is enforced: Task 1 step 3 requires reusing the frame-to-ContentPart conversion rather than duplicating it, and Task 2 requires the existing registration pattern rather than a parallel one. The tool produces the same `llm.ContentPart` shape as `mediaingress.Prepare`, so an agent-taken photo and a user-sent one are identical downstream -- coherent with Part 4's use of the same seam. No dependency on Parts 1-5. Type consistency: the `Tool` interface (`Name`/`Execute`) and `camera.Service.Capture` are used as they exist.
