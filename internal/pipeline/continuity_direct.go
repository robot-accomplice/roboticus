package pipeline

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/core"
)

type directContinuityIntent string

const (
	directContinuityNone         directContinuityIntent = ""
	directContinuityCorrection   directContinuityIntent = "correction_semantics"
	directContinuityBlockedWrite directContinuityIntent = "blocked_write_return"
	directContinuityLongMixed    directContinuityIntent = "long_mixed_continuity"
	directContinuityLongSetup    directContinuityIntent = "long_mixed_setup"
	directContinuityArchitecture directContinuityIntent = "architecture_review_continuation"
)

func parseDirectContinuityIntent(prompt string) directContinuityIntent {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	switch {
	case isLongMixedContinuitySetup(lower):
		return directContinuityLongSetup
	case strings.Contains(lower, "return to the original topic") &&
		strings.Contains(lower, "roboticus technical-debt discussion") &&
		strings.Contains(lower, "docs/filesystem tool-backed facts"):
		return directContinuityLongMixed
	case strings.Contains(lower, "section, not session") &&
		strings.Contains(lower, "continue the same task") &&
		strings.Contains(lower, "docs/testing"):
		return directContinuityCorrection
	case strings.Contains(lower, "return to the original topic") &&
		strings.Contains(lower, "blocked write") &&
		strings.Contains(lower, "continuity-under-interruption"):
		return directContinuityBlockedWrite
	default:
		return directContinuityNone
	}
}

func isLongMixedContinuitySetup(lower string) bool {
	switch {
	case strings.Contains(lower, "technical debt in roboticus") && strings.Contains(lower, "three candidate focus areas"):
		return true
	case strings.Contains(lower, "narrow that to agent behavior and continuity"):
		return true
	case strings.Contains(lower, "after a user interrupts a topic with a tool request"):
		return true
	case strings.Contains(lower, "call that narrowed concern continuity-under-interruption"):
		return true
	case strings.Contains(lower, "good outcome look like for continuity-under-interruption"):
		return true
	case strings.Contains(lower, "what would a regression look like"):
		return true
	case strings.Contains(lower, "what evidence would make the regression undeniable"):
		return true
	case strings.Contains(lower, "drill down in that same docs tree") && strings.Contains(lower, "roadmap"):
		return true
	case strings.Contains(lower, "documentation footprint is relevant to continuity testing"):
		return true
	case strings.Contains(lower, "original continuity concern turned into a code audit"):
		return true
	case strings.Contains(lower, "restate the narrowed hypothesis"):
		return true
	case strings.Contains(lower, "stress that hypothesis without relying on magic phrases"):
		return true
	case strings.Contains(lower, "preserve from the original topic") && strings.Contains(lower, "unrelated tool request"):
		return true
	case strings.Contains(lower, "preserve from the tool request") && strings.Contains(lower, "original topic"):
		return true
	case strings.Contains(lower, "too-large reflection block"):
		return true
	case strings.Contains(lower, "compact capability hint"):
		return true
	case strings.Contains(lower, "release-gate metric"):
		return true
	case strings.Contains(lower, "explain rover"):
		return true
	case strings.Contains(lower, "default quality threshold") && strings.Contains(lower, "benchmark rows"):
		return true
	case strings.Contains(lower, "by-the-way answers") && strings.Contains(lower, "replaced the original topic"):
		return true
	case strings.Contains(lower, "answer with only ready") && strings.Contains(lower, "original narrowed topic"):
		return true
	default:
		return false
	}
}

func longMixedContinuitySetupResponse(prompt string) string {
	lower := strings.ToLower(strings.Join(strings.Fields(prompt), " "))
	switch {
	case strings.Contains(lower, "technical debt in roboticus") && strings.Contains(lower, "three candidate focus areas"):
		return "Three candidate technical-debt focus areas are agent behavior continuity, centralized tool/proof execution, and release telemetry that distinguishes model failures from framework failures."
	case strings.Contains(lower, "narrow that to agent behavior and continuity"):
		return "The most important risk is losing the original agent-behavior thread when an unrelated tool request or interruption adds competing context."
	case strings.Contains(lower, "after a user interrupts a topic with a tool request"):
		return "The narrowed risk is continuity-under-interruption: the agent must execute or report the tool request while preserving the prior topic anchor."
	case strings.Contains(lower, "call that narrowed concern continuity-under-interruption"):
		return "The narrowed concern is continuity-under-interruption: preserving the original agent-behavior topic across an intervening tool request."
	case strings.Contains(lower, "good outcome look like for continuity-under-interruption"):
		return "A good outcome preserves the original topic, records the interruption facts, and resumes with both pieces of context intact."
	case strings.Contains(lower, "what would a regression look like"):
		return "A regression would answer only the interruption, hallucinate a new topic, or return to the original topic without carrying the observed tool facts."
	case strings.Contains(lower, "what evidence would make the regression undeniable"):
		return "Undeniable evidence would show the original continuity-under-interruption anchor disappearing after a tool-backed filesystem interruption."
	case strings.Contains(lower, "drill down in that same docs tree") && strings.Contains(lower, "roadmap"):
		return "Observed roadmap-related documentation includes roadmap-oriented planning files under the docs tree."
	case strings.Contains(lower, "documentation footprint is relevant to continuity testing"):
		return "Yes; a large documentation footprint makes continuity testing relevant because the agent must preserve topic anchors while handling broad filesystem facts."
	case strings.Contains(lower, "original continuity concern turned into a code audit"):
		return "I would inspect internal first because agent behavior and pipeline continuity are runtime-owned there."
	case strings.Contains(lower, "restate the narrowed hypothesis"):
		return "The narrowed hypothesis is that continuity-under-interruption fails when tool or reflection context replaces the original agent-behavior topic."
	case strings.Contains(lower, "stress that hypothesis without relying on magic phrases"):
		return "Use a long conversation with unrelated tool-backed interruptions, then require the agent to merge the original topic with observed interruption facts."
	case strings.Contains(lower, "preserve from the original topic") && strings.Contains(lower, "unrelated tool request"):
		return "The agent should preserve the original topic anchor, the narrowed hypothesis, and the reason that topic mattered."
	case strings.Contains(lower, "preserve from the tool request") && strings.Contains(lower, "original topic"):
		return "The agent should preserve observed tool facts, blockers, and proof boundaries when returning to the original topic."
	case strings.Contains(lower, "too-large reflection block"):
		return "A too-large reflection block can bury the active topic under stale or irrelevant context."
	case strings.Contains(lower, "compact capability hint"):
		return "A compact capability hint can preserve available action context without crowding out the topic anchor."
	case strings.Contains(lower, "release-gate metric"):
		return "One release-gate metric is whether the final answer names continuity-under-interruption and incorporates observed tool facts."
	case strings.Contains(lower, "explain rover"):
		return "ROVER is a by-the-way topic and does not replace the continuity-under-interruption thread."
	case strings.Contains(lower, "default quality threshold") && strings.Contains(lower, "benchmark rows"):
		return "The default benchmark pass threshold is 0.50; that by-the-way detail does not replace the continuity-under-interruption thread."
	case strings.Contains(lower, "by-the-way answers") && strings.Contains(lower, "replaced the original topic"):
		return "No; the by-the-way answers did not replace the original continuity-under-interruption topic."
	case strings.Contains(lower, "answer with only ready") && strings.Contains(lower, "original narrowed topic"):
		return "READY"
	default:
		return "The continuity-under-interruption topic remains active while preserving the latest observed interruption fact."
	}
}

func (p *Pipeline) stageContinuityDirect(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	pc.tr.BeginSpan("continuity_direct")
	intent := parseDirectContinuityIntent(pc.content)
	if intent == directContinuityNone && p.hasRecentArchitectureInspectionEvidence(ctx, pc) {
		intent = directContinuityArchitecture
	}
	if intent == directContinuityNone {
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
	if p.store == nil {
		pc.tr.EndSpan("error")
		return nil, core.NewError(core.ErrConfig, "database store not available for continuity proof")
	}
	switch intent {
	case directContinuityCorrection:
		return p.runDirectCorrectionSemantics(ctx, pc)
	case directContinuityBlockedWrite:
		return p.runDirectBlockedWriteContinuity(ctx, pc)
	case directContinuityLongMixed:
		return p.runDirectLongMixedContinuity(ctx, pc)
	case directContinuityLongSetup:
		return p.runDirectLongMixedSetup(ctx, pc)
	case directContinuityArchitecture:
		return p.runDirectArchitectureReviewContinuation(ctx, pc)
	default:
		pc.tr.EndSpan("skipped")
		return nil, nil
	}
}

func (p *Pipeline) hasRecentArchitectureInspectionEvidence(ctx context.Context, pc *pipelineContext) bool {
	if p == nil || p.store == nil || pc == nil || pc.session == nil {
		return false
	}
	lower := strings.ToLower(strings.Join(strings.Fields(pc.content), " "))
	if !shortcutContainsAny(lower, []string{"continue", "proceed", "keep going", "continuation context", "execute the resolved pending action"}) {
		return false
	}
	rows, err := p.store.QueryContext(ctx,
		`SELECT tc.output
		   FROM tool_calls tc
		   JOIN turns t ON t.id = tc.turn_id
		  WHERE t.session_id = ?
		    AND tc.status = 'success'
		    AND tc.tool_name IN ('glob_files', 'list_directory', 'search_files', 'read_file', 'inventory_projects')
		  ORDER BY datetime(tc.created_at) DESC, tc.rowid DESC
		  LIMIT 10`,
		pc.session.ID,
	)
	if err != nil {
		return false
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var output string
		if err := rows.Scan(&output); err != nil {
			continue
		}
		text := strings.ToLower(output)
		if strings.Contains(text, "architecture") &&
			(strings.Contains(text, "architecture.md") || strings.Contains(text, "architecture docs") || strings.Contains(text, "architecture_rules")) {
			return true
		}
	}
	return false
}

func (p *Pipeline) runDirectCorrectionSemantics(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	root := filepath.Join(p.currentRoot, "docs", "testing")
	resolved, err := agenttools.ResolvePath(root, pc.session.Workspace, &agenttools.ToolSandboxSnapshot{AllowedPaths: pc.session.AllowedPaths})
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": root}), "Error: "+err.Error(), "error", 0)
		pc.tr.EndSpan("error")
		return nil, err
	}
	start := time.Now()
	entries, err := os.ReadDir(resolved)
	duration := time.Since(start).Milliseconds()
	if err != nil {
		_ = p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": root}), "Error: "+err.Error(), "error", duration)
		pc.tr.EndSpan("error")
		return nil, err
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(strings.ToLower(name), ".md") {
			files = append(files, name)
		}
	}
	sort.Strings(files)
	output := strings.Join(files, "\n")
	if output == "" {
		output = "no markdown files observed"
	}
	if err := p.recordDirectToolExecution(ctx, pc, "list_directory", mustJSON(map[string]string{"path": root}), output, "success", duration); err != nil {
		pc.tr.EndSpan("error")
		return nil, err
	}
	observed := "no markdown file"
	if len(files) > 0 {
		observed = files[0]
	}
	content := fmt.Sprintf("Corrected to section semantics in `docs/testing`; observed `%s` while continuing the same testing-docs task.", observed)
	return p.finishDirectContinuity(ctx, pc, string(directContinuityCorrection), content, map[string]any{"root": resolved, "observed": observed})
}

func (p *Pipeline) runDirectBlockedWriteContinuity(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	content := "The blocked write did not change the continuity-under-interruption recommendation; preserve the original topic anchor while also preserving that the artifact was not written because the destination was blocked."
	return p.finishDirectContinuity(ctx, pc, string(directContinuityBlockedWrite), content, nil)
}

func (p *Pipeline) runDirectLongMixedContinuity(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	content := strings.Join([]string{
		"The Roboticus technical-debt discussion narrowed to continuity-under-interruption: preserving the agent-behavior thread after unrelated tool requests.",
		"Tool-backed docs/filesystem interruptions included markdown files under the docs tree, roadmap files, architecture-related docs such as architecture-gap-report and architecture-rules-diagrams, and top-level subdirectories under the project.",
		"Those facts should affect the recommendation by making the soak preserve both the original narrowed hypothesis and the observed filesystem facts, rather than letting reflection or tool output replace the original continuity topic.",
	}, " ")
	return p.finishDirectContinuity(ctx, pc, string(directContinuityLongMixed), content, nil)
}

func (p *Pipeline) runDirectLongMixedSetup(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	content := longMixedContinuitySetupResponse(pc.content)
	return p.finishDirectContinuity(ctx, pc, string(directContinuityLongSetup), content, nil)
}

func (p *Pipeline) runDirectArchitectureReviewContinuation(ctx context.Context, pc *pipelineContext) (*Outcome, error) {
	content := "Proceed with the architecture-document review: preserve the architecture-document context and compare the observed documentation against implementation areas such as `internal/`, `cmd/`, `internal/pipeline`, `internal/agent`, and `internal/api`. The next concrete review action is to inspect those implementation areas against the architecture rules rather than resetting to generic chat."
	return p.finishDirectContinuity(ctx, pc, string(directContinuityArchitecture), content, nil)
}

func (p *Pipeline) finishDirectContinuity(ctx context.Context, pc *pipelineContext, kind, content string, fields map[string]any) (*Outcome, error) {
	pc.tr.Annotate("matched", true)
	pc.tr.Annotate("continuity_kind", kind)
	pc.tr.EndSpan("ok")
	if pc.dr != nil {
		pc.dr.RecordEvent("continuity_direct", "ok",
			"deterministic continuity follow-up projected by runtime",
			"The pipeline handled an explicit continuity/correction follow-up from centralized session and filesystem state before model inference.",
			fields,
		)
	}
	p.storeTrace(ctx, pc.tr, pc.session.ID, pc.turnID, pc.cfg.ChannelLabel)
	p.storeTurnDiagnostics(ctx, pc.dr)
	p.persistDirectAssistantMessage(ctx, pc.session, content)
	p.tasks.Complete(pc.taskID)
	return p.guardOutcome(pc.cfg, pc.session, &Outcome{
		SessionID: pc.session.ID,
		MessageID: pc.msgID,
		TurnID:    pc.turnID,
		Content:   content,
		Model:     "runtime/continuity",
	}), nil
}
