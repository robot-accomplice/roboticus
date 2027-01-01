// Code organization: part of package daemon, split from daemon_adapters_execution.go (~500-line cap).
package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/agent"
	"roboticus/internal/agent/policy"
	"roboticus/internal/agent/skills"
	"roboticus/internal/db"
	"roboticus/internal/ledgervocab"
	"roboticus/internal/llm"
	"roboticus/internal/pipeline"
	"roboticus/internal/session"
)

// skillRelevanceEmbedder adapts *llm.EmbeddingClient to skills.RelevanceEmbedder
// so the skills package can run its semantic activation gate without importing
// internal/llm (which would risk an import cycle). It embeds with
// TaskClassification — the same task the guard semantic classifier uses — so the
// turn↔description comparison is symmetric and in-distribution for the pinned,
// task-prefixed embedder (see internal/pipeline/semantic_classifier.go and
// decisions.json "Embed nomic-embed-text in-distribution").
type skillRelevanceEmbedder struct {
	ec *llm.EmbeddingClient
}

func (e *skillRelevanceEmbedder) Embed(ctx context.Context, text string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, text, llm.TaskClassification)
}

// productKnowledgeEmbedder adapts *llm.EmbeddingClient to productknowledge.Embedder. The grounding
// gate is asymmetric retrieval (a question against documentation passages), so the two sides use
// the search-query and search-document task prefixes its threshold was calibrated with
// (TestProductKnowledgeGroundingCalibrationSoak).
type productKnowledgeEmbedder struct {
	ec *llm.EmbeddingClient
}

func (e *productKnowledgeEmbedder) EmbedQuery(ctx context.Context, text string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, text, llm.TaskSearchQuery)
}

func (e *productKnowledgeEmbedder) EmbedDocument(ctx context.Context, text string) ([]float32, error) {
	return e.ec.EmbedSingle(ctx, text, llm.TaskSearchDocument)
}

// skillAdapter bridges skills.Matcher → pipeline.SkillMatcher.
type skillAdapter struct {
	matcher *skills.Matcher
	tools   *agent.ToolRegistry
	store   *db.Store
	// policy and approvals police each tool-chain step as the agent Loop polices its tool calls.
	// Either may be nil (tests, minimal builds); the RiskSafe gate in checkChainStep still holds.
	policy    *policy.Engine
	approvals *policy.ApprovalManager
}

func (a *skillAdapter) TryMatch(ctx context.Context, session *session.Session, content string) *pipeline.SkillDispatch {
	skill := a.matcher.MatchContext(ctx, content)
	if skill == nil {
		return nil
	}

	switch skill.Type {
	case skills.Instruction:
		a.touchSkillUsage(ctx, skill.Name())
		// Instruction skills STEER the model: their body becomes model-facing
		// guidance for the turn, not the user-facing reply. The pipeline injects
		// it into the prompt and still runs inference (design north-star: the
		// framework preserves the model's cognition, it never replaces a correct
		// answer with the skill's canned text — ghola Iran regression).
		return &pipeline.SkillDispatch{Guidance: skill.Body}
	case skills.Structured:
		// Structured skills run a tool chain and return a real result; that
		// short-circuit is legitimate (it is not canned prose replacing the model).
		if outcome := a.executeToolChain(ctx, session, skill, content); outcome != nil {
			return &pipeline.SkillDispatch{Outcome: outcome}
		}
		return nil
	}
	return nil
}

// executeToolChain runs each step in a structured skill's tool chain sequentially,
// passing the previous step's output as context to the next step via a params
// substitution variable. Returns nil to fall through to inference if the skill
// has no tool chain or the tool registry is unavailable.
func (a *skillAdapter) executeToolChain(ctx context.Context, sess *session.Session, skill *skills.Skill, userInput string) *pipeline.Outcome {
	chain := skill.Manifest.ToolChain
	if len(chain) == 0 || a.tools == nil {
		log.Debug().Str("skill", skill.Name()).Msg("structured skill has no tool chain or no tool registry; falling through to inference")
		return nil
	}

	tctx := &agent.ToolContext{
		SessionID: sess.ID,
		AgentName: sess.AgentName,
	}

	run := a.newChainRun(ctx, skill.Name(), skill.Hash)
	var lastOutput string
	for i, step := range chain {
		stepNo := i + 1
		tool := a.tools.Get(step.ToolName)
		if tool == nil {
			log.Warn().Str("tool", step.ToolName).Int("step", stepNo).Str("skill", skill.Name()).Msg("tool not found in registry; aborting skill chain")
			msg := fmt.Sprintf("Skill %q failed: tool %q not found (step %d)", skill.Name(), step.ToolName, stepNo)
			run.recordStep(ctx, stepNo, step.ToolName, "", msg, ledgervocab.ToolCallStatusUnknownTool, 0)
			return &pipeline.Outcome{SessionID: sess.ID, Content: msg}
		}

		// Build params JSON: merge default params with dynamic substitutions. Built before the
		// checks so a refused step records the exact input it was refused for.
		params := a.buildParams(step.Params, userInput, lastOutput)

		// Every step passes the RiskSafe gate, the policy engine and the approval manager before
		// it runs (see checkChainStep). A refusal stops the chain and is written to tool_calls and
		// policy_decisions.
		if denial, status := a.checkChainStep(sess, tool, params); denial != nil {
			log.Warn().Str("tool", step.ToolName).Int("step", stepNo).Str("skill", skill.Name()).
				Str("rule", denial.Rule).Str("reason", denial.Reason).Msg("skill tool chain refused a step")
			run.recordStep(ctx, stepNo, step.ToolName, params, denial.Reason, status, 0)
			run.recordDenial(ctx, step.ToolName, *denial)
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content: fmt.Sprintf("Skill %q refused at step %d (%s): %s.",
					skill.Name(), stepNo, step.ToolName, denial.Reason),
			}
		}

		started := time.Now()
		result, err := tool.Execute(ctx, params, tctx)
		elapsed := time.Since(started).Milliseconds()
		if err != nil {
			log.Warn().Err(err).Str("tool", step.ToolName).Int("step", stepNo).Str("skill", skill.Name()).Msg("tool chain step failed")
			run.recordStep(ctx, stepNo, step.ToolName, params, err.Error(), ledgervocab.ToolCallStatusError, elapsed)
			return &pipeline.Outcome{
				SessionID: sess.ID,
				Content:   fmt.Sprintf("Skill %q failed at step %d (%s): %v", skill.Name(), stepNo, step.ToolName, err),
			}
		}

		var output string
		if result != nil {
			output = result.Output
			lastOutput = result.Output
		}
		run.recordStep(ctx, stepNo, step.ToolName, params, output, ledgervocab.ToolCallStatusSuccess, elapsed)
	}

	if lastOutput == "" {
		lastOutput = fmt.Sprintf("Skill %q completed successfully.", skill.Name())
	}
	a.touchSkillUsage(ctx, skill.Name())

	return &pipeline.Outcome{
		SessionID: sess.ID,
		Content:   lastOutput,
	}
}

func (a *skillAdapter) touchSkillUsage(ctx context.Context, name string) {
	if a == nil || a.store == nil || strings.TrimSpace(name) == "" {
		return
	}
	if err := db.NewSkillsRepository(a.store).TouchSkillUsage(ctx, name); err != nil && !errors.Is(err, db.ErrNoRowsAffected) {
		log.Debug().Err(err).Str("skill", name).Msg("skill usage touch failed")
	}
}

// buildParams constructs a JSON params string for a tool invocation.
// It substitutes {{input}} with the user's message and {{previous}} with the
// output of the previous tool chain step.
func (a *skillAdapter) buildParams(defaults map[string]string, userInput, previousOutput string) string {
	if len(defaults) == 0 {
		// No explicit params — pass the user input directly.
		return userInput
	}

	resolved := make(map[string]string, len(defaults))
	for k, v := range defaults {
		v = strings.ReplaceAll(v, "{{input}}", userInput)
		v = strings.ReplaceAll(v, "{{previous}}", previousOutput)
		resolved[k] = v
	}

	data, err := json.Marshal(resolved)
	if err != nil {
		return userInput
	}
	return string(data)
}
