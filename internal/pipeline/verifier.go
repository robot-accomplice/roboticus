package pipeline

import (
	"context"
	"strings"

	agenttools "roboticus/internal/agent/tools"
	"roboticus/internal/llm"
	sessionpkg "roboticus/internal/session"
)

// VerificationIssue captures one reason a response should be revised.
type VerificationIssue struct {
	Code   string
	Detail string
}

// VerificationResult is the outcome of a lightweight post-reasoning check.
type VerificationResult struct {
	Passed bool
	Issues []VerificationIssue
	// ClaimAudits carries per-claim provenance judgments so traces and
	// observability layers can show exactly which claims were supported,
	// anchored, or flagged. Populated even on passing runs.
	ClaimAudits []ClaimAudit
}

func (vr VerificationResult) HasIssue(code string) bool {
	for _, issue := range vr.Issues {
		if issue.Code == code {
			return true
		}
	}
	return false
}

func (vr VerificationResult) HasAnyIssue(codes ...string) bool {
	set := make(map[string]struct{}, len(codes))
	for _, code := range codes {
		set[code] = struct{}{}
	}
	for _, issue := range vr.Issues {
		if _, ok := set[issue.Code]; ok {
			return true
		}
	}
	return false
}

// ClaimAudit is a structured record of a verifier decision on a single claim.
type ClaimAudit struct {
	Sentence          string   `json:"sentence"`
	Certainty         string   `json:"certainty"`
	CertaintyUpgraded bool     `json:"certainty_upgraded,omitempty"`
	Supported         bool     `json:"supported"`
	Anchored          bool     `json:"anchored"`
	Reconciled        bool     `json:"reconciled"`
	Contested         bool     `json:"contested,omitempty"`
	ProofSatisfied    bool     `json:"proof_satisfied,omitempty"`
	IssueCode         string   `json:"issue_code,omitempty"`
	KeywordHits       int      `json:"keyword_hits"`
	ProofRequired     []string `json:"proof_required,omitempty"`
	MissingProof      []string `json:"missing_proof,omitempty"`
}

// VerificationContext carries the minimum state needed to sanity-check
// whether an answer matches the available evidence and the user request.
type VerificationContext struct {
	UserPrompt           string
	Intent               string
	Complexity           string
	PlannedAction        string
	Intents              []string
	MemoryContext        string
	HasEvidence          bool
	HasGaps              bool
	HasFreshnessRisk     bool
	HasContradictions    bool
	HasCanonicalEvidence bool
	MemoryGapKind        sessionpkg.MemoryGapKind
	MissingMemoryTiers   []string
	MemoryConfidence     int
	PolicySensitive      bool
	RequiresFreshness    bool
	RequiresActionPlan   bool
	Subgoals             []string
	// WorldKnowledgeSubgoals is the set of Subgoals the embedding intent classifier
	// confidently judged general-knowledge questions (Gate 2). Their answers come from
	// parametric knowledge, so the unsupported_subgoal check treats them as
	// evidence-optional and does not trigger a wasted verifier repair. Nil/empty means
	// "classify every subgoal as evidence-requiring" — today's behaviour, so the field
	// being unset (tests, string-compat callers) never changes verdicts.
	WorldKnowledgeSubgoals map[string]bool
	EvidenceItems          []string
	Contradictions         []sessionpkg.ContradictionEvidence
	ToolResults            []ToolResultEntry
	ArtifactProofs         []agenttools.ArtifactProof
	SourceArtifactProofs   []agenttools.ArtifactReadProof
	InspectionProofs       []agenttools.InspectionProof
	ExpectedArtifacts      []ExpectedArtifactSpec
	SourceArtifacts        []string
	ArtifactConformance    ArtifactConformance
	SourceConformance      SourceArtifactConformance

	// Executive state surfaces the current plan, assumptions, unresolved
	// questions, verified conclusions, decision checkpoints, and stopping
	// criteria so the verifier can check a response against durable task state.
	UnresolvedQuestions []string
	VerifiedConclusions []string
	StoppingCriteria    []string

	// CertaintyClassifier is the optional embedding-backed semantic
	// classifier used by claim extraction to tag certainty when none of
	// the lexical markers in verifier_claims.go match. Nil means
	// lexical-only behaviour, which is what tests rely on by default.
	CertaintyClassifier *llm.SemanticClassifier
}

// BuildVerificationContext builds the guard-facing verification context. It takes the semantic
// classifier because ctx.Intent FEEDS THE GUARDS: this site used to derive it from substring
// matching alone, so "what model of laptop" could land as model_identity and "balance" as
// financial_action -- deciding a gating intent by keyword, exactly what the semantic classifier
// was made authoritative to prevent. nil semantic degrades to the keyword fallback inside
// ClassifyIntentSemanticFirst.
func BuildVerificationContext(session *Session, semantic *SemanticIntentClassifier) VerificationContext {
	ctx := VerificationContext{}
	if session == nil {
		return ctx
	}

	msgs := session.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == "user" {
			ctx.UserPrompt = msgs[i].Content
			break
		}
	}
	ctx.Intent = session.TaskIntent()
	ctx.Complexity = session.TaskComplexity()
	ctx.PlannedAction = session.TaskPlannedAction()
	if ctx.Intent == "" && ctx.UserPrompt != "" {
		intent, _ := ClassifyIntentSemanticFirst(context.Background(), semantic, ctx.UserPrompt)
		ctx.Intent = string(intent)
	}
	if ctx.Intent != "" {
		ctx.Intents = []string{ctx.Intent}
	}
	ctx.MemoryContext = session.MemoryContext()

	// Typed evidence only. Compatibility callers that still set only
	// MemoryContext are normalized at the session boundary when
	// SetMemoryContext derives a VerificationEvidence artifact.
	if ve := session.VerificationEvidence(); ve != nil {
		ctx.HasEvidence = ve.HasEvidence
		ctx.HasGaps = ve.HasGaps
		ctx.HasFreshnessRisk = ve.HasFreshnessRisks
		ctx.HasContradictions = ve.HasContradictions
		ctx.HasCanonicalEvidence = ve.HasCanonicalEvidence
		ctx.MemoryGapKind = ve.MemoryGapKind
		ctx.MissingMemoryTiers = append([]string(nil), ve.MissingMemoryTiers...)
		ctx.MemoryConfidence = ve.MemoryConfidenceInfluence
		ctx.Contradictions = append([]sessionpkg.ContradictionEvidence(nil), ve.Contradictions...)
		ctx.EvidenceItems = append([]string(nil), ve.EvidenceItems...)
		ctx.UnresolvedQuestions = append([]string(nil), ve.UnresolvedQuestions...)
		ctx.VerifiedConclusions = append([]string(nil), ve.VerifiedConclusions...)
		ctx.StoppingCriteria = append([]string(nil), ve.StoppingCriteria...)
	}
	ctx.ToolResults = currentTurnToolResults(session)
	ctx.ArtifactProofs = toolResultArtifactProofs(ctx.ToolResults)
	ctx.SourceArtifactProofs = toolResultReadProofs(ctx.ToolResults)
	ctx.InspectionProofs = toolResultInspectionProofs(ctx.ToolResults)
	artifactContract := ParseArtifactPromptContract(ctx.UserPrompt)
	ctx.ExpectedArtifacts = artifactContract.ExpectedOutputs
	ctx.SourceArtifacts = artifactContract.SourceInputs
	ctx.ArtifactConformance = CompareArtifactConformance(ctx.ExpectedArtifacts, ctx.ArtifactProofs)
	ctx.SourceConformance = CompareSourceArtifactConformance(ctx.SourceArtifacts, ctx.SourceArtifactProofs)
	ctx.EvidenceItems = append(ctx.EvidenceItems, toolResultEvidenceItems(ctx.ToolResults)...)
	if len(ctx.ArtifactProofs) > 0 || len(ctx.SourceArtifactProofs) > 0 {
		ctx.HasEvidence = true
		ctx.HasCanonicalEvidence = true
	}
	if verificationNeedsSessionContinuity(ctx.UserPrompt) {
		historyEvidence := verificationSessionHistoryEvidence(session, ctx.UserPrompt)
		if len(historyEvidence) > 0 {
			ctx.EvidenceItems = append(ctx.EvidenceItems, historyEvidence...)
			ctx.HasEvidence = true
			ctx.HasCanonicalEvidence = true
			ctx.HasGaps = false
			ctx.MemoryGapKind = sessionpkg.MemoryGapNone
			ctx.MissingMemoryTiers = nil
			ctx.MemoryConfidence = sessionpkg.MemoryConfidenceReinforces
		}
	}

	ctx.Subgoals = normalizeSemanticSubgoals(session.TaskSubgoals())
	if len(ctx.Subgoals) == 0 {
		ctx.Subgoals = normalizeSemanticSubgoals(verificationSubgoals(ctx.UserPrompt))
	}
	// Conversational/identity subgoals are excluded SEMANTICALLY at the pipeline layer
	// (Pipeline.buildVerificationContext, via the embedding intent classifier) — RCA CC-2,
	// replaces the phrase denylist. BuildVerificationContext derives the raw subgoal set only.
	ctx.PolicySensitive = verificationPolicySensitive(ctx.UserPrompt, ctx.Intent)
	ctx.RequiresFreshness = verificationRequiresFreshness(ctx.UserPrompt, ctx.Intent)
	ctx.RequiresActionPlan = verificationRequiresActionPlan(ctx.UserPrompt, ctx.Subgoals)

	return ctx
}

// verificationSubgoals derives the task subgoals a response must cover from a user prompt.
func verificationSubgoals(prompt string) []string {
	prompt = stripOutputShapeDirectives(prompt)
	var goals []string
	for _, task := range extractSubtasks(prompt) {
		if trimmed := strings.TrimSpace(task); trimmed != "" {
			goals = append(goals, trimmed)
		}
	}
	if len(goals) > 0 {
		return goals
	}
	goals = nil
	for _, part := range strings.FieldsFunc(prompt, func(r rune) bool {
		return r == '?' || r == ';'
	}) {
		trimmed := strings.TrimSpace(part)
		if trimmed != "" {
			goals = append(goals, trimmed)
		}
	}
	if len(goals) > 1 {
		return goals
	}
	if strings.Contains(strings.ToLower(prompt), " and ") {
		goals = nil
		for _, part := range strings.Split(prompt, " and ") {
			trimmed := strings.TrimSpace(part)
			if trimmed != "" {
				goals = append(goals, trimmed)
			}
		}
		if len(goals) > 1 {
			return goals
		}
	}
	return goals
}
