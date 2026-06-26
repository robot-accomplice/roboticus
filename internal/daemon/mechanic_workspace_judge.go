// mechanic_workspace_judge.go — daemon adapter that satisfies the mechanic
// workspace domain's bounded grounding-judge seam.
//
// The mechanic workspace domain (internal/mechanic) depends only on the narrow
// mechanic.workspaceJudge interface. This adapter is the concrete wiring: it
// reuses the SAME bounded-classification pattern as the central grounding judge
// (internal/pipeline/grounding_judge.go) — a narrow LLM seam, a strict-JSON
// verdict, a bounded timeout, and fail-safe defaults — rather than inventing a
// parallel judge framework. It classifies an AMBIGUOUS file (an abandoned test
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
	"time"

	"roboticus/internal/core"
	"roboticus/internal/llm"
	"roboticus/internal/mechanic"
)

// BuildMechanicWorkspaceJudgeFromConfig builds a bounded workspace grounding judge
// for offline/CLI use (`roboticus mechanic workspace`), backed by a MINIMAL LLM
// service constructed from config + keystore. It returns nil when no providers are
// configured or the service cannot be built, so the workspace domain degrades to
// mechanical-only (the judge is purely additive). Provider keys resolve through the
// keystore when it is unlocked; a locked keystore or a cloud-only install without
// keys simply means cloud judge calls fail-safe to working-file verdicts, while
// local providers (Ollama, the bundled chat host) still classify keyless.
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
	if ks != nil && ks.IsUnlocked() {
		llm.KeyResolver = func(keystoreKey string) string { return ks.GetOrEmpty(keystoreKey) }
	}
	// nil store: the judge needs only Complete routing, not store-backed routing
	// weights/funding state (NewService guards every store use on non-nil), so this
	// stays a lightweight, contention-free construction for a one-shot CLI command.
	svc, err := llm.NewService(llm.ServiceConfig{
		Providers: providers,
		Primary:   cfg.Models.Primary,
		Fallbacks: fallbacks,
	}, nil)
	if err != nil {
		return nil
	}
	// Skip when the judge's call ROUTES to a slow local model: its 6s-bounded
	// (workspaceJudgeTimeout) classify call cannot complete on a CPU-bound local
	// model, so it fails per file — and on the daemon heartbeat that repetition is
	// an inference storm that trips the local breaker (RCA 2026-06-26). ClassifyFile
	// is fail-safe (keep the file), so skipping degrades to mechanical-only with the
	// same outcome. Route-aware, NOT "is a cloud provider configured": prod has cloud
	// providers configured-but-off yet routes its empty-judge-model call to the local
	// primary, which the old anyNonLocalProvider gate missed.
	if svc.RouteIsLocal(effectiveWorkspaceJudgeModel(cfg)) {
		return nil
	}
	return newMechanicWorkspaceJudge(svc, cfg.Agent.GroundingJudgeModel)
}

// effectiveWorkspaceJudgeModel resolves the model the workspace judge's call will
// actually use: the configured grounding_judge_model, or the primary when unset
// (an empty Model routes to the primary). This is the route RouteIsLocal must test
// — testing a configured-but-unused cloud provider instead is what let the storm
// through (prod's grounding_judge_model is empty, so the call rides the local primary).
func effectiveWorkspaceJudgeModel(cfg *core.Config) string {
	if m := strings.TrimSpace(cfg.Agent.GroundingJudgeModel); m != "" {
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
	if d.llm.RouteIsLocal(effectiveWorkspaceJudgeModel(d.cfg)) {
		return nil
	}
	return newMechanicWorkspaceJudge(d.llm, d.cfg.Agent.GroundingJudgeModel)
}

// workspaceJudgeTimeout bounds one classification call. Mirrors the grounding
// judge's default; the workspace judge is off the agent turn entirely, so a tight
// bound keeps the propose pass responsive and the LLM cost capped.
const workspaceJudgeTimeout = 6 * time.Second

// workspaceJudgeLLM is the narrow seam this adapter needs from the LLM service,
// identical in shape to pipeline.GroundingJudgeLLM. *llm.Service satisfies it.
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
	cctx, cancel := context.WithTimeout(ctx, workspaceJudgeTimeout)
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
		return keep, nil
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
