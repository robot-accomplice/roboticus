// mechanic_workspace_judge.go — daemon adapter that satisfies the mechanic
// workspace domain's bounded grounding-judge seam.
//
// The mechanic workspace domain (internal/mechanic) depends only on the narrow
// mechanic.workspaceJudge interface. This adapter is the concrete wiring: it
// reuses the SAME bounded-classification pattern the deleted per-turn grounding
// judge used — a narrow LLM seam, a strict-JSON verdict, a bounded timeout, and
// fail-safe defaults — rather than inventing a parallel judge framework. It is
// now the only judge in the tree: it is operator-driven and propose-only, not a
// per-turn stage, so the latency argument that deleted the per-turn judges does
// not reach it. It classifies an AMBIGUOUS file (an abandoned test
// fixture or an orphaned vault note) as detritus or a working file.
//
// SAFETY: this judge can ONLY ever add a propose-only candidate. It never moves
// or deletes anything; the apply still requires the operator's confirm through
// the mechanic shell. Every failure path (nil llm, error, timeout, unparseable
// verdict, missing field) returns a working-file verdict so the operator's file
// is kept. A nil adapter is never wired (the domain degrades to mechanical-only).
package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"kopos/internal/core"
	"kopos/internal/llm"
	"kopos/internal/mechanic"
)

// BuildMechanicWorkspaceJudgeFromConfig builds a bounded workspace grounding judge
// for offline/CLI use (`kopos mechanic repair`), backed by a MINIMAL LLM
// service constructed from config + keystore. It returns nil when no providers are
// configured, the service cannot be built, or the judge's route is not local (the
// judge is pinned local and never uses cloud — see below), so the workspace domain
// degrades to mechanical-only (the judge is purely additive). Provider keys resolve
// through the keystore when it is unlocked; the local route (Ollama, the bundled chat
// host) classifies keyless.
//
// It reuses llm.ProvidersFromConfig and the same newMechanicWorkspaceJudge adapter
// the daemon heartbeat uses, so the CLI and daemon judges are identical.
func BuildMechanicWorkspaceJudgeFromConfig(cfg *core.Config, ks *core.Keystore) mechanic.WorkspaceJudge {
	if cfg == nil {
		return nil
	}
	providers, fallbacks := llm.ProvidersFromConfig(cfg)
	if len(providers) == 0 {
		return nil
	}
	llm.InstallKeystoreResolver(ks)
	// nil store: the judge needs only Complete routing, not store-backed routing
	// weights/funding state (NewService guards every store use on non-nil), so this
	// stays a lightweight, contention-free construction for a one-shot CLI command.
	svc, err := llm.NewService(llm.ServiceConfig{
		// The service resolves keys through THIS keystore rather than whatever was last
		// installed process-wide (KOP-120 (#354)).
		KeyResolver:          llm.KeystoreResolver(ks),
		Providers:            providers,
		Primary:              cfg.Models.Primary,
		DailyInferenceBudget: cfg.Treasury.DailyInferenceBudget,
		// This service is pinned to a LOCAL route, so the bundled chat host serves it and the
		// sidecar --ctx-size is its real window. Without it the dispatch guard would measure
		// against the static model table, which guesses from the model name (KOP-201).
		BundledChatCtxSize: resolveChatTuning(cfg).CtxSize,
		Fallbacks:          fallbacks,
	}, nil)
	if err != nil {
		return nil
	}
	// Run the judge ONLY when its call routes to a LOCAL model, and pin it there
	// (ClassifyFile sets NoEscalate + a local model). Hygiene/maintenance
	// classification must NEVER ride a paid cloud provider: that is the whole point of
	// the CC-4 local pin the reranker already has (operator directive). The old gate
	// was inverted — it ran the judge only when the route was NOT local, which let an
	// empty-judge-model call escalate to OpenRouter. When the route is not local,
	// degrade to mechanical-only; ClassifyFile is fail-safe (keep the file), so the
	// operator can still classify by hand — we never make a cloud call.
	if !svc.RouteIsLocal(effectiveWorkspaceJudgeModel(cfg)) {
		return nil
	}
	return newMechanicWorkspaceJudge(svc, effectiveWorkspaceJudgeModel(cfg))
}

// effectiveWorkspaceJudgeModel resolves the model the workspace judge's call will
// actually use: the configured mechanic_model, or the primary when unset
// (an empty Model routes to the primary). This is the route RouteIsLocal must test
// — testing a configured-but-unused cloud provider instead is what let the storm
// through (prod's mechanic_model is empty, so the call rides the local primary).
func effectiveWorkspaceJudgeModel(cfg *core.Config) string {
	if m := strings.TrimSpace(cfg.Agent.MechanicModel); m != "" {
		return m
	}
	return cfg.Models.Primary
}

// effectiveLLMRerankerModel pins the LLM reranker — a background retrieval caller — to the
// configured local primary when no reranker model is set (RCA CC-4). An empty Model would
// let the router re-decide per rerank and drift to cloud if a fallback exists; the reranker
// already sets NoEscalate, so binding it to the primary keeps the whole recall path local by
// construction. Mirrors effectiveWorkspaceJudgeModel (that caller resolves empty->primary too).
func effectiveLLMRerankerModel(cfg *core.Config) string {
	if m := strings.TrimSpace(cfg.Memory.LLMRerankerModel); m != "" {
		return m
	}
	return cfg.Models.Primary
}

// maintenanceWorkspaceJudge returns the workspace judge for the maintenance
// heartbeat, or nil when the judge's call would route to a slow local model — the
// confirmed delayed-start 6s inference storm (RCA 2026-06-26, pinned by the
// caller-id goroutine stack). See BuildMechanicWorkspaceJudgeFromConfig.
func (d *Daemon) maintenanceWorkspaceJudge() mechanic.WorkspaceJudge {
	if d.llm == nil {
		return nil
	}
	// Never route hygiene classification to cloud: run ONLY when the judge's call
	// routes to a local model (ClassifyFile pins it there with NoEscalate). When the
	// route is not local, degrade to mechanical-only rather than escalate to a paid
	// provider (operator directive; the inverted old gate is what let the heartbeat
	// hammer OpenRouter). See BuildMechanicWorkspaceJudgeFromConfig.
	if !d.llm.RouteIsLocal(effectiveWorkspaceJudgeModel(d.cfg)) {
		return nil
	}
	// Route-health skip: even on a local route, never classify files while the bundled
	// chat host is present but NOT yet healthy (mid-load). Judging on a loading model is
	// the worst-case contention on the single serial slot (recorded: judge calls
	// collided with a cold load and stretched a user turn to ~296s).
	if state := d.ChatSidecarState(); state != "" && state != "healthy" {
		return nil
	}
	inner := newMechanicWorkspaceJudge(d.llm, effectiveWorkspaceJudgeModel(d.cfg))
	if inner == nil {
		return nil
	}
	// Memoize verdicts across heartbeats so a STABLE file is judged by the LLM at most
	// once instead of every ~60s cycle — the flood that starved the single serial local
	// slot (recorded: 63 deadline-timeouts in 11 min). Correct regardless of which slot
	// the judge lands on.
	return cachingWorkspaceJudge{inner: inner, cache: d.workspaceVerdictCache()}
}

// workspaceVerdictCache lazily builds the process-lifetime verdict cache.
func (d *Daemon) workspaceVerdictCache() *workspaceJudgeVerdictCache {
	d.workspaceJudgeCacheMu.Lock()
	defer d.workspaceJudgeCacheMu.Unlock()
	if d.workspaceJudgeCache == nil {
		d.workspaceJudgeCache = &workspaceJudgeVerdictCache{verdicts: make(map[string]mechanic.FileVerdict)}
	}
	return d.workspaceJudgeCache
}

// workspaceJudgeVerdictCache memoizes file verdicts keyed by content-identity
// (path + size + mtime), so re-running the workspace domain each maintenance
// heartbeat re-judges only files that actually changed.
type workspaceJudgeVerdictCache struct {
	mu       sync.Mutex
	verdicts map[string]mechanic.FileVerdict
}

func (c *workspaceJudgeVerdictCache) get(key string) (mechanic.FileVerdict, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.verdicts[key]
	return v, ok
}

func (c *workspaceJudgeVerdictCache) put(key string, v mechanic.FileVerdict) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.verdicts[key] = v
}

// workspaceVerdictCacheKey identifies a file by path + coarse content facts. Any real
// edit (size or mtime change) yields a new key and re-judges; a stable file hits.
func workspaceVerdictCacheKey(ev mechanic.FileEvidence) string {
	return fmt.Sprintf("%s|%d|%d", ev.RelPath, ev.SizeBytes, ev.ModTime.UnixNano())
}

// cachingWorkspaceJudge wraps a WorkspaceJudge with the memoization above. Errors are
// NOT cached (fail-safe: a transient judge error retries next cycle rather than
// sticking a file as unclassified).
type cachingWorkspaceJudge struct {
	inner mechanic.WorkspaceJudge
	cache *workspaceJudgeVerdictCache
}

func (j cachingWorkspaceJudge) ClassifyFile(ctx context.Context, ev mechanic.FileEvidence) (mechanic.FileVerdict, error) {
	key := workspaceVerdictCacheKey(ev)
	if v, ok := j.cache.get(key); ok {
		return v, nil
	}
	v, err := j.inner.ClassifyFile(ctx, ev)
	if err != nil {
		return v, err
	}
	j.cache.put(key, v)
	return v, nil
}

// workspaceJudgeTimeout bounds one classification call. Mirrors the grounding
// judge's default; the workspace judge is off the agent turn entirely, so a tight
// bound keeps the propose pass responsive and the LLM cost capped.
const workspaceJudgeTimeout = 6 * time.Second

// workspaceJudgeLLM is the narrow seam this adapter needs from the LLM service,
// identical in shape to pipeline.TurnAnalysisLLM. *llm.Service satisfies it.
type workspaceJudgeLLM interface {
	Complete(ctx context.Context, req *llm.Request) (*llm.Response, error)
}

// mechanicWorkspaceJudge is the concrete mechanic.workspaceJudge implementation.
type mechanicWorkspaceJudge struct {
	llm   workspaceJudgeLLM
	model string // fast route; empty => router default
}

// newMechanicWorkspaceJudge constructs the adapter, or returns nil when no LLM
// service is available so the mechanic domain degrades to mechanical-only.
func newMechanicWorkspaceJudge(svc workspaceJudgeLLM, model string) mechanic.WorkspaceJudge {
	if svc == nil {
		return nil
	}
	return &mechanicWorkspaceJudge{llm: svc, model: model}
}

const workspaceJudgeSystemPrompt = "You are a strict adjudicator deciding whether a stale file in an autonomous agent's workspace is ABANDONED DETRITUS (a leftover test fixture or an orphaned note the operator no longer needs) or a WORKING FILE the operator may still want. Be conservative: when in doubt, it is a working file. Judge ONLY from the provided evidence. Reply with STRICT JSON and nothing else: {\"classification\": \"detritus\"|\"working_file\", \"confidence\": <0.0-1.0>, \"reason\": \"<short>\"}."

// ClassifyFile issues a bounded classification call and maps the verdict onto the
// mechanic types. Any failure returns a working-file verdict (fail-safe: keep the
// operator's file), so the caller never proposes a file the judge could not
// confidently classify.
func (j *mechanicWorkspaceJudge) ClassifyFile(ctx context.Context, ev mechanic.FileEvidence) (mechanic.FileVerdict, error) {
	keep := mechanic.FileVerdict{Classification: mechanic.VerdictWorkingFile, Confidence: 0}
	if j == nil || j.llm == nil {
		return keep, nil
	}
	// Tag the caller (Rule 14) so a failed maintenance classification is attributable
	// by name in the inference-failure log instead of dumping a throttled goroutine
	// stack from an "untagged" caller.
	cctx, cancel := context.WithTimeout(core.WithLLMCaller(ctx, "mechanic_workspace_judge"), workspaceJudgeTimeout)
	defer cancel()

	var b strings.Builder
	b.WriteString("File: " + ev.Name + "\n")
	_, _ = fmt.Fprintf(&b, "Size: %d bytes\n", ev.SizeBytes)
	b.WriteString("Last modified: " + ev.ModTime.Format(time.RFC3339) + "\n")
	b.WriteString("Why flagged: " + ev.WhyFlagged + "\n\n")
	b.WriteString("Content snippet:\n" + ev.Snippet + "\n\n")
	b.WriteString("Is this abandoned detritus, or a working file the operator may still want?")

	req := &llm.Request{
		Model: j.model,
		// NoEscalate pins this hygiene call to its (local) route with no fallback
		// fan-out, so it can NEVER escalate to a paid cloud provider — the caller only
		// wires this judge when the route is local (see maintenanceWorkspaceJudge /
		// BuildMechanicWorkspaceJudgeFromConfig). Belt-and-suspenders for that gate.
		NoEscalate: true,
		Messages: []llm.Message{
			{Role: "system", Content: workspaceJudgeSystemPrompt},
			{Role: "user", Content: b.String()},
		},
	}
	// APPROVED OFF-PIPELINE LLM CALLER: the mechanic workspace judge is a bounded,
	// propose-only file classifier — same class as the grounding judge. It never
	// feeds agent output, never executes tools, and can only ADD a propose-only
	// candidate (apply still requires operator confirm via the mechanic shell). It
	// fails safe to a working-file verdict on any error. See the off-pipeline LLM
	// caller registry in ARCHITECTURE.md.
	resp, err := j.llm.Complete(cctx, req)
	if err != nil {
		// Return the error, not a verdict: the file was not judged. A timeout or a yield to a
		// user turn returned (keep, nil) before, so cachingWorkspaceJudge stored "working file"
		// for every file a slow route timed out on, and the pass went on to the next file and
		// timed out again. The caller still keeps the file (judgeDetritus never proposes on error).
		return keep, err
	}
	if resp == nil {
		return keep, nil
	}
	return parseWorkspaceVerdict(resp.Content), nil
}

// parseWorkspaceVerdict extracts the strict-JSON verdict, tolerating a fenced
// block or surrounding prose. Any parse failure or unknown classification yields
// a working-file verdict (fail-safe).
func parseWorkspaceVerdict(raw string) mechanic.FileVerdict {
	keep := mechanic.FileVerdict{Classification: mechanic.VerdictWorkingFile}
	s := strings.TrimSpace(raw)
	if i := strings.IndexByte(s, '{'); i >= 0 {
		if k := strings.LastIndexByte(s, '}'); k > i {
			s = s[i : k+1]
		}
	}
	var parsed struct {
		Classification string  `json:"classification"`
		Confidence     float64 `json:"confidence"`
		Reason         string  `json:"reason"`
	}
	if err := json.Unmarshal([]byte(s), &parsed); err != nil {
		return keep
	}
	if strings.TrimSpace(strings.ToLower(parsed.Classification)) != string(mechanic.VerdictDetritus) {
		// Anything that is not an explicit detritus verdict keeps the file.
		return mechanic.FileVerdict{Classification: mechanic.VerdictWorkingFile, Confidence: parsed.Confidence, Reason: parsed.Reason}
	}
	return mechanic.FileVerdict{Classification: mechanic.VerdictDetritus, Confidence: parsed.Confidence, Reason: parsed.Reason}
}
