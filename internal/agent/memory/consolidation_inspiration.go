package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
	"roboticus/internal/db"
)

const phaseInspirationName = "inspiration_reflection"

// InspirationPrompt instructs the model to synthesize grounded proactive ideas strictly from the
// supplied episodes, facts, and open loops, citing exact evidence refs.
// Its %d is memory.inspiration.ideas_per_run (inspirationPrompt), the cap ParseInspirationReply applies.
const InspirationPrompt = `You are reviewing a user's recent episodes, known facts, and open loops while the assistant is idle.
Propose at most %d concrete, helpful proactive ideas the assistant could suggest to the user.
Every idea MUST cite at least one exact evidence ref from the input (for example "semantic_memory:abc" or "episodic_memory:def" or "working_memory:ghi").
Never invent facts or evidence refs that are not in the input. If nothing genuinely useful stands out, return {"ideas": []}.
The input can list Past Proposals that the user already accepted or rejected, with the user's reason. Do not propose an idea like a rejected one, and do not repeat an accepted one. Past Proposals are not evidence: never cite them.
Respond with JSON only:
{"ideas":[{"title":"short title","rationale":"why this matters now","next_step":"concrete proposed action","evidence":["semantic_memory:..."]}]}`

// ParsedInspirationIdea is one candidate idea decoded from the reflection model reply.
type ParsedInspirationIdea struct {
	Title     string   `json:"title"`
	Rationale string   `json:"rationale"`
	NextStep  string   `json:"next_step"`
	Evidence  []string `json:"evidence"`
}

// ParseInspirationReply decodes the JSON reply of the reflection pass.
func ParseInspirationReply(raw string, maxIdeas int) ([]ParsedInspirationIdea, bool) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, false
	}
	if strings.HasPrefix(text, "```") {
		if idx := strings.Index(text, "\n"); idx >= 0 {
			text = text[idx+1:]
		}
		text = strings.TrimSuffix(strings.TrimSpace(text), "```")
		text = strings.TrimSpace(text)
	}
	start := strings.Index(text, "{")
	end := strings.LastIndex(text, "}")
	if start < 0 || end <= start {
		return nil, false
	}
	var wrapper struct {
		Ideas []ParsedInspirationIdea `json:"ideas"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &wrapper); err != nil {
		return nil, false
	}
	var out []ParsedInspirationIdea
	for _, idea := range wrapper.Ideas {
		idea.Title = strings.TrimSpace(idea.Title)
		idea.Rationale = strings.TrimSpace(idea.Rationale)
		idea.NextStep = strings.TrimSpace(idea.NextStep)
		if idea.Title == "" || idea.Rationale == "" || idea.NextStep == "" {
			continue
		}
		out = append(out, idea)
		if len(out) >= maxIdeas {
			break
		}
	}
	return out, true
}

func formatReflectionInput(in db.ReflectionInputs, snippetRunes int) (string, map[string]bool) {
	valid := make(map[string]bool, in.Total())
	var b strings.Builder
	writeSection := func(header string, items []db.ReflectionSnippet) {
		if len(items) == 0 {
			return
		}
		fmt.Fprintf(&b, "## %s\n", header)
		for _, it := range items {
			valid[it.Ref] = true
			fmt.Fprintf(&b, "- [%s] (%s) %s\n", it.Ref, it.Label, safeUTF8Truncate(strings.Join(strings.Fields(it.Content), " "), snippetRunes))
		}
		b.WriteByte('\n')
	}
	writeSection("Open Loops", in.Loops)
	writeSection("Recent Facts", in.Facts)
	writeSection("Recent Episodes", in.Episodes)
	if len(in.Past) > 0 {
		b.WriteString("## Past Proposals\n")
		for _, d := range in.Past {
			fmt.Fprintf(&b, "- (%s) %s: %s", d.Status, safeUTF8Truncate(d.Title, snippetRunes), safeUTF8Truncate(d.NextStep, snippetRunes))
			if reason := strings.TrimSpace(d.Reason); reason != "" {
				fmt.Fprintf(&b, ". Reason: %s", safeUTF8Truncate(strings.Join(strings.Fields(reason), " "), snippetRunes))
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	return b.String(), valid
}

func inspirationDedupHash(title, _ string) string {
	norm := strings.ToLower(strings.Join(strings.Fields(title), " "))
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])
}

// phaseInspirationReflection runs the Dreaming Phase 3 idle reflection pass, reading recent
// episodes, facts, and open loops and persisting grounded candidate ideas for agency.
func (p *ConsolidationPipeline) phaseInspirationReflection(ctx context.Context, store *db.Store) int {
	if store == nil || p.FactExtractor == nil {
		notePhase(ctx, phaseInspirationName, 0, "no model extractor configured")
		return 0
	}
	if p.turnBusy() {
		notePhase(ctx, phaseInspirationName, 0, "skipped: turn in flight")
		return 0
	}
	repo := db.NewInspirationRepository(store)
	if p.Inspiration.MaxPendingIdeas > 0 {
		if pendingCount, perr := repo.CountPendingIdeas(ctx); perr == nil && pendingCount >= p.Inspiration.MaxPendingIdeas {
			notePhase(ctx, phaseInspirationName, 0, fmt.Sprintf("skipped: pending idea backlog (%d) reached cap (%d)", pendingCount, p.Inspiration.MaxPendingIdeas))
			return 0
		}
	}
	evidenceMaxAge := p.Inspiration.EvidenceMaxAgeDays
	if evidenceMaxAge == 0 {
		evidenceMaxAge = -1 // Settings() maps negative config to 0 (unlimited); preserve unlimited for LoadReflectionInputs.
	}
	inputs, err := repo.LoadReflectionInputs(ctx, p.Inspiration.Episodes, p.Inspiration.Facts, p.Inspiration.OpenLoops, p.Inspiration.OpenLoopMaxAgeDays, evidenceMaxAge)
	if err != nil {
		log.Warn().Err(err).Msg("inspiration reflection: load inputs failed")
		notePhase(ctx, phaseInspirationName, 0, "load inputs failed: "+err.Error())
		return 0
	}
	past, err := repo.RecentDecidedIdeas(ctx, p.Inspiration.PastProposals)
	if err != nil {
		log.Warn().Err(err).Msg("inspiration reflection: load past proposals failed")
		notePhase(ctx, phaseInspirationName, 0, "load past proposals failed: "+err.Error())
		return 0
	}
	inputs.Past = past
	if inputs.Total() == 0 {
		notePhase(ctx, phaseInspirationName, 0, "no episodes, facts, or open loops to reflect on")
		return 0
	}

	userPrompt, validRefs := formatReflectionInput(inputs, p.Inspiration.SnippetRunes)
	if lastReq, lerr := repo.LastReflectionRequest(ctx); lerr == nil && lastReq != "" && lastReq == userPrompt {
		notePhase(ctx, phaseInspirationName, inputs.Total(), "skipped: reflection inputs unchanged since last run")
		return 0
	}
	var call FactCall
	var callErr error
	start := time.Now()
	byTurn := p.yieldingCall(ctx, p.FactExtraction.TurnPoll, func(reqCtx context.Context) {
		call, callErr = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System:    inspirationPrompt(p.Inspiration.IdeasPerRun),
			User:      userPrompt,
			MaxTokens: p.Inspiration.MaxTokens,
			Caller:    "memory_idle_review",
		})
	})

	logRow := db.InspirationLogRow{
		ID:            db.NewID(),
		InputEpisodes: len(inputs.Episodes),
		InputFacts:    len(inputs.Facts),
		InputLoops:    len(inputs.Loops),
		Model:         call.Model,
		Request:       userPrompt,
		Response:      call.Response,
		DurationMS:    time.Since(start).Milliseconds(),
	}

	written := 0
	switch {
	case byTurn:
		logRow.Status = "cancelled"
		notePhase(ctx, phaseInspirationName, inputs.Total(), "yielded to interactive turn")
	case callErr != nil:
		logRow.Status = "error"
		logRow.Error = callErr.Error()
		notePhase(ctx, phaseInspirationName, inputs.Total(), "model call failed: "+callErr.Error())
	default:
		written = persistGroundedInspirationIdeas(ctx, repo, call, inputs.Total(), p.Inspiration, validRefs, &logRow)
	}

	if rerr := repo.RecordReflectionLog(ctx, logRow); rerr != nil {
		log.Warn().Err(rerr).Msg("inspiration reflection: record log failed")
	}
	return written
}

func persistGroundedInspirationIdeas(
	ctx context.Context,
	repo *db.InspirationRepository,
	call FactCall,
	inputTotal int,
	settings core.InspirationSettings,
	validRefs map[string]bool,
	logRow *db.InspirationLogRow,
) int {
	ideas, parsed := ParseInspirationReply(call.Response, settings.IdeasPerRun)
	if !parsed {
		logRow.Status = "unparsed"
		notePhase(ctx, phaseInspirationName, inputTotal, "model reply was not valid inspiration JSON")
		return 0
	}
	var priorRecent []db.InspirationDedupCandidate
	if settings.DedupLookbackHours > 0 {
		var rerr error
		priorRecent, rerr = repo.RecentIdeasForDedup(ctx, settings.DedupLookbackHours)
		if rerr != nil {
			log.Warn().Err(rerr).Msg("inspiration reflection: load recent ideas for dedup failed")
		}
	}
	var batchSeen []db.InspirationDedupCandidate
	written := 0
	for _, idea := range ideas {
		verified := filterVerifiedEvidenceRefs(idea.Evidence, validRefs)
		// Guardrail: never store an ungrounded idea with zero verified evidence citations.
		if len(verified) == 0 {
			continue
		}
		cand := db.InspirationDedupCandidate{
			Title:        idea.Title,
			NextStep:     idea.NextStep,
			EvidenceRefs: verified,
		}
		if settings.DedupLookbackHours > 0 &&
			(isDuplicateInspirationIdea(cand, priorRecent, settings.DedupSimilarityThreshold) ||
				isTokenDuplicateInspirationIdea(cand, batchSeen, settings.DedupSimilarityThreshold)) {
			continue
		}
		inserted, ierr := repo.InsertIdea(ctx, db.InspirationIdeaRow{
			ID:           db.NewID(),
			Title:        idea.Title,
			Rationale:    idea.Rationale,
			NextStep:     idea.NextStep,
			EvidenceRefs: verified,
			DedupHash:    inspirationDedupHash(idea.Title, idea.NextStep),
			Model:        call.Model,
		})
		if ierr != nil {
			log.Warn().Err(ierr).Str("title", idea.Title).Msg("inspiration reflection: insert idea failed")
			continue
		}
		if inserted {
			written++
			batchSeen = append(batchSeen, cand)
		}
	}
	if written == 0 {
		logRow.Status = "empty"
		notePhase(ctx, phaseInspirationName, inputTotal, "no new grounded ideas")
	} else {
		logRow.Status = "ok"
		logRow.IdeasWritten = written
		notePhase(ctx, phaseInspirationName, inputTotal, "")
	}
	return written
}

func filterVerifiedEvidenceRefs(refs []string, validRefs map[string]bool) []string {
	var verified []string
	seenRef := map[string]bool{}
	for _, ref := range refs {
		ref = strings.TrimSpace(ref)
		if validRefs[ref] && !seenRef[ref] {
			verified = append(verified, ref)
			seenRef[ref] = true
		}
	}
	return verified
}

// inspirationPrompt is InspirationPrompt for at most n ideas.
func inspirationPrompt(n int) string { return fmt.Sprintf(InspirationPrompt, n) }
