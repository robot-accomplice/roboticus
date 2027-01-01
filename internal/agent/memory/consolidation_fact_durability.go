// Code organization: the fact_durability step of idle curation (docs/design/dreaming-durable-facts.md).
package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
)

const phaseFactDurabilityName = "fact_durability"

// FactDurabilityPrompt is the system message of a decision request: a numbered list of facts in, the
// numbers of the durable ones out. When unsure the model chooses decaying, because a false durable
// fact never fades and a false decaying one only fades.
const FactDurabilityPrompt = `You sort facts for the long-term memory of a personal assistant.
A fact is durable when it stays true until the principal changes it: who the principal is, their family and other relationships, where they live, their contact details and those of people they know, and their standing preferences and rules for the assistant.
A fact is decaying when it describes the present moment, a plan, an event, a trip, a booking, a purchase, a meal, a place visited, where the principal is staying (a hotel or other lodging, however long the stay), or anything else that stops being true on its own. A fact about the world that is not about the principal or a person they know is decaying.
When you are not sure, the fact is decaying.
Return only JSON, with no other text: {"durable":[the numbers of the durable facts]}
Return {"durable":[]} when no fact is durable.`

// FactSupersessionPrompt is the system message of a supersession request: one new durable fact and
// the numbered older durable facts in, the numbers of the older facts it makes false out.
const FactSupersessionPrompt = `You keep the long-term memory of a personal assistant correct.
Read the new fact and the numbered older facts. List each older fact that cannot be true at the same time as the new fact: the same attribute of the same person or thing, with a different value. Example: "lives in Lausanne" after "lives in Geneva".
Do not list an older fact that the new fact only refines or adds detail to ("lives at Rue X 1, Geneva" after "lives in Switzerland"). Do not list an older fact that can be true at the same time (a person can have two email addresses; where a person stays on a trip is not where they live).
Return only JSON, with no other text: {"replaces":[the numbers of the older facts that are now false]}
Return {"replaces":[]} when the new fact makes no older fact false.`

// fact_durability_log statuses beyond the fact extraction ones.
const (
	durabilityStatusNotPrincipal = "not_principal"
	durabilityReasonNotPrincipal = "a source of the fact is not the principal"
)

// numberedFacts renders sentences as a numbered list, one a line, from 1.
func numberedFacts(sentences []string) string {
	var b strings.Builder
	for i, s := range sentences {
		fmt.Fprintf(&b, "%d. %s\n", i+1, oneLine(s))
	}
	return b.String()
}

// parseNumberList reads {"<key>":[numbers]} from a model reply and returns the numbers in 1..n, each
// once. ok is false when the reply holds no such object.
func parseNumberList(content, key string, n int) (picked []int, ok bool) {
	obj, found := firstJSONObject(content)
	if !found {
		return nil, false
	}
	var raw map[string][]json.Number
	if err := json.Unmarshal([]byte(obj), &raw); err != nil {
		return nil, false
	}
	list, present := raw[key]
	if !present {
		return nil, false
	}
	seen := map[int]bool{}
	for _, v := range list {
		i, err := strconv.Atoi(v.String())
		if err != nil || i < 1 || i > n || seen[i] {
			continue
		}
		seen[i] = true
		picked = append(picked, i)
	}
	return picked, true
}

// firstJSONObject returns the first balanced {...} in s.
func firstJSONObject(s string) (string, bool) {
	start := strings.Index(s, "{")
	if start < 0 {
		return "", false
	}
	depth := 0
	for i := start; i < len(s); i++ {
		switch s[i] {
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return s[start : i+1], true
			}
		}
	}
	return "", false
}

// phaseFactDurability decides durable or decaying for the undecided facts, and lets each new durable
// fact supersede the older durable facts it makes false. It returns how many facts it decided.
func (p *ConsolidationPipeline) phaseFactDurability(ctx context.Context, store *db.Store) int {
	cfg := p.FactDurability
	if !cfg.Enabled {
		notePhase(ctx, phaseFactDurabilityName, 0, "disabled by memory.fact_durability.disabled")
		return 0
	}
	if p.FactExtractor == nil {
		notePhase(ctx, phaseFactDurabilityName, 0, "no model service: durability needs the maintenance model")
		return 0
	}
	repo := db.NewFactDurabilityRepository(store)
	pending, err := repo.PendingDurability(ctx, factCategory, cfg.UnitsPerRun, cfg.MaxAttempts)
	if err != nil {
		log.Warn().Err(err).Msg("fact durability: could not read pending facts")
		notePhase(ctx, phaseFactDurabilityName, 0, "could not read pending facts: "+err.Error())
		return 0
	}
	if len(pending) == 0 {
		notePhase(ctx, phaseFactDurabilityName, 0, "no fact waits for a durability decision")
		return 0
	}
	var ask []db.PendingDurableFact
	var fixed []db.DurabilityRecord
	skipped := 0
	for _, f := range pending {
		switch p.factIsPrincipals(f) {
		case principalYes:
			ask = append(ask, f)
		case principalNo:
			fixed = append(fixed, db.DurabilityRecord{SemanticID: f.ID, Status: durabilityStatusNotPrincipal,
				Durability: db.DurabilityDecaying, Reason: durabilityReasonNotPrincipal, Attempts: f.Attempts})
		default:
			skipped++ // unrecorded source and no way to resolve its scope here: decide in the daemon's run
		}
	}
	decided := 0
	if len(fixed) > 0 {
		if err := repo.CommitDurability(ctx, fixed); err != nil {
			log.Warn().Err(err).Msg("fact durability: could not write the decisions")
		} else {
			decided += len(fixed)
		}
	}
	reason := ""
	for start := 0; start < len(ask); start += cfg.BatchSize {
		if p.turnBusy() {
			reason = consolidationYieldedRestReason
			break
		}
		batch := ask[start:min(start+cfg.BatchSize, len(ask))]
		n, durable, yielded := p.decideDurability(ctx, repo, batch)
		decided += n
		for _, f := range durable {
			if p.turnBusy() {
				break // the new durable fact keeps its decision; supersession waits for the next run
			}
			if p.supersedeOlder(ctx, repo, f) {
				yielded = true
				break
			}
		}
		if yielded {
			reason = consolidationYieldedCancelReason
			break
		}
	}
	if reason == "" && skipped > 0 {
		reason = fmt.Sprintf("%d facts from messages with no recorded authority wait: this run cannot resolve their session's authority", skipped)
	}
	notePhase(ctx, phaseFactDurabilityName, len(pending), reason)
	return decided
}

type principalAnswer int

const (
	principalUnknown principalAnswer = iota
	principalYes
	principalNo
)

// factIsPrincipals says whether every source of fact f is the principal. A source stored before
// message authority was recorded is resolved by its session scope, with the pipeline's own authority
// rules (PrincipalScope); with no resolver the answer is unknown and the fact waits.
func (p *ConsolidationPipeline) factIsPrincipals(f db.PendingDurableFact) principalAnswer {
	switch f.Source {
	case db.FactSourcePrincipal:
		return principalYes
	case db.FactSourceUnrecorded:
		if p.PrincipalScope == nil {
			return principalUnknown
		}
		for _, scope := range f.ScopeKeys {
			if !p.PrincipalScope(scope) {
				return principalNo
			}
		}
		return principalYes
	default:
		return principalNo
	}
}

// decideDurability sends one batch and writes its decisions. It returns how many facts it decided,
// the facts it made durable (oldest first), and whether a turn cancelled the request.
func (p *ConsolidationPipeline) decideDurability(ctx context.Context, repo *db.FactDurabilityRepository, batch []db.PendingDurableFact) (int, []db.PendingDurableFact, bool) {
	cfg := p.FactDurability
	sentences := make([]string, len(batch))
	for i, f := range batch {
		sentences[i] = f.Sentence
	}
	var call FactCall
	var err error
	start := time.Now()
	byTurn := p.yieldingCall(ctx, p.FactExtraction.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System: FactDurabilityPrompt, User: numberedFacts(sentences), MaxTokens: cfg.MaxTokens,
			Caller: "memory_fact_durability",
		})
	})
	millis := time.Since(start).Milliseconds()
	recs := make([]db.DurabilityRecord, len(batch))
	for i, f := range batch {
		recs[i] = db.DurabilityRecord{SemanticID: f.ID, Attempts: f.Attempts + 1, Model: call.Model,
			Request: call.Request, Response: call.Response, Millis: millis}
	}
	var durable []db.PendingDurableFact
	decided := 0
	switch {
	case byTurn:
		for i := range recs {
			recs[i].Status, recs[i].Attempts = factStatusCancelled, batch[i].Attempts
		}
	case err != nil:
		for i := range recs {
			recs[i].Status, recs[i].Error = factStatusError, err.Error()
		}
	default:
		picked, ok := parseNumberList(call.Response, "durable", len(batch))
		if !ok {
			for i := range recs {
				recs[i].Status = factStatusUnparsed
			}
			break
		}
		isDurable := map[int]bool{}
		for _, n := range picked {
			isDurable[n-1] = true
		}
		for i := range recs {
			recs[i].Status, recs[i].Durability = db.ExtractionStatusOK, db.DurabilityDecaying
			if isDurable[i] {
				recs[i].Durability = db.DurabilityDurable
				durable = append(durable, batch[i])
			}
		}
		decided = len(batch)
	}
	if err := repo.CommitDurability(ctx, recs); err != nil {
		log.Warn().Err(err).Msg("fact durability: could not write the decisions")
		return 0, nil, byTurn
	}
	return decided, durable, byTurn
}

// supersedeOlder asks which older durable facts the new durable fact f makes false, and retires
// them. It returns true when a turn cancelled the request.
func (p *ConsolidationPipeline) supersedeOlder(ctx context.Context, repo *db.FactDurabilityRepository, f db.PendingDurableFact) bool {
	cfg := p.FactDurability
	older, err := repo.SupersessionCandidates(ctx, factCategory, f.ID, f.At, cfg.MaxCandidates)
	if err != nil {
		log.Warn().Err(err).Str("semantic_id", f.ID).Msg("fact durability: could not read older durable facts")
		return false
	}
	if len(older) == 0 {
		return false
	}
	lines := make([]string, len(older))
	ids := make([]string, len(older))
	for i, o := range older {
		lines[i], ids[i] = o.Sentence, o.ID
	}
	user := "New fact: " + oneLine(f.Sentence) + "\nOlder facts:\n" + numberedFacts(lines)
	var call FactCall
	start := time.Now()
	byTurn := p.yieldingCall(ctx, p.FactExtraction.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System: FactSupersessionPrompt, User: user, MaxTokens: cfg.MaxTokens,
			Caller: "memory_fact_supersession",
		})
	})
	candidates, _ := json.Marshal(ids)
	rec := db.SupersessionRecord{SemanticID: f.ID, Candidates: string(candidates), Superseded: "[]",
		Model: call.Model, Request: call.Request, Response: call.Response, Millis: time.Since(start).Milliseconds()}
	var replaced []string
	switch {
	case byTurn:
		rec.Status = factStatusCancelled
	case err != nil:
		rec.Status, rec.Error = factStatusError, err.Error()
	default:
		picked, ok := parseNumberList(call.Response, "replaces", len(older))
		if !ok {
			rec.Status = factStatusUnparsed
			break
		}
		rec.Status = db.ExtractionStatusOK
		for _, n := range picked {
			replaced = append(replaced, ids[n-1])
		}
		out, _ := json.Marshal(replaced)
		rec.Superseded = string(out)
	}
	n, err := repo.CommitSupersession(ctx, rec, replaced)
	if err != nil {
		log.Warn().Err(err).Str("semantic_id", f.ID).Msg("fact durability: could not write the supersession")
	} else if n > 0 {
		log.Info().Str("semantic_id", f.ID).Int("superseded", n).Msg("fact durability: a new durable fact superseded older ones")
	}
	return byTurn
}

// RunFactDurability runs the durability step alone, for the measurement harness
// (scripts/factproto -mode durability). It returns how many facts it decided.
func (p *ConsolidationPipeline) RunFactDurability(ctx context.Context, store *db.Store) int {
	return p.phaseFactDurability(ctx, store)
}
