package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/rs/zerolog/log"

	"kopos/internal/db"
)

// phaseEntitiesName names the entity typing step in the curation record.
const phaseEntitiesName = "entity_typing"

// EntityTypingPrompt is the system message of an entity typing request. It is a separate request
// from fact extraction: each change to the extraction prompt so far changed how the model worded
// the other facts, and recall fell (docs/decisions/2026-12-09-fact-extraction-model.md).
const EntityTypingPrompt = `You find the names in facts for the long-term memory of a personal assistant.
Each line is one fact: its id, a tab, then its sentence.
For each fact, list each name that the sentence states: a person, an organization, or a place.
A name is a proper name, such as "Ashley", "easyJet", "Madeira" or "Melia Madeira Mare".
A description is not a name: "a hotel in Madeira", "the gardens", "the flight", "his wife".
The principal and the assistant are not names: do not list them.
Return only JSON, with no other text:
{"facts":[{"id":"...","names":[{"name":"...","type":"person|organization|place"}]}]}
Give every fact, with "names":[] when the sentence states no name.`

// Entity types in the reply.
const (
	entityPerson       = "person"
	entityOrganization = "organization"
	entityPlace        = "place"
)

// principalSubjects are the fact subjects that mean the principal, before the principal's names.
var principalSubjects = map[string]bool{"principal": true, "the principal": true, "i": true, "we": true, "user": true, "the user": true}

// phaseEntities finds the people, organizations and places that extracted facts name, and writes
// them to relationship_memory and place_memory, with links from places to the contacts and the
// principal a fact connects to them (dreaming plan F5). It yields to a turn as fact extraction
// does. It returns how many facts it typed.
func (p *ConsolidationPipeline) phaseEntities(ctx context.Context, store *db.Store) int {
	cfg := p.FactExtraction
	if !cfg.Enabled || p.FactExtractor == nil {
		notePhase(ctx, phaseEntitiesName, 0, "fact extraction does not run")
		return 0
	}
	repo := db.NewFactRepository(store)
	typed := 0
	for request := 0; typed < cfg.UnitsPerRun; request++ {
		facts, err := repo.PendingEntityFacts(ctx, cfg.EntityFactsPerRequest, cfg.MaxAttempts)
		if err != nil {
			notePhase(ctx, phaseEntitiesName, typed, "could not read pending facts: "+err.Error())
			return typed
		}
		if len(facts) == 0 {
			if request == 0 {
				notePhase(ctx, phaseEntitiesName, 0, "no extracted fact waits for entity typing")
			}
			return typed
		}
		if p.turnBusy() {
			notePhase(ctx, phaseEntitiesName, typed, "a turn started; the rest waits for the next idle run")
			return typed
		}
		n, yielded := p.typeEntities(ctx, repo, facts)
		typed += n
		if yielded {
			notePhase(ctx, phaseEntitiesName, typed, "a turn started during a request; the request was cancelled")
			return typed
		}
	}
	return typed
}

// typeEntities sends one request for facts, writes what it finds and records the result.
func (p *ConsolidationPipeline) typeEntities(ctx context.Context, repo *db.FactRepository, facts []db.EntityFact) (typed int, yielded bool) {
	cfg := p.FactExtraction
	var call FactCall
	var err error
	start := time.Now()
	byTurn := p.yieldingCall(ctx, cfg.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System: EntityTypingPrompt, User: EntityTypingText(facts), MaxTokens: cfg.MaxTokens,
		})
	})
	millis := time.Since(start).Milliseconds()
	names, parsed := ParseEntityReply(call.Response)
	recs := make([]db.EntityTypingRecord, 0, len(facts))
	for _, f := range facts {
		rec := db.EntityTypingRecord{FactID: f.FactID, At: f.At, Attempts: f.Attempts + 1, Model: call.Model,
			Request: call.Request, Response: call.Response, Millis: millis}
		named, listed := names[f.FactID]
		switch {
		case byTurn:
			rec.Status, rec.Attempts = factStatusCancelled, f.Attempts
		case err != nil:
			rec.Status, rec.Error = factStatusError, err.Error()
		case !parsed:
			rec.Status = factStatusUnparsed
		case !listed:
			rec.Status, rec.Error = factStatusError, "the reply does not list this fact"
		default:
			rec.Status = factStatusOK
			rec.Entities, rec.Links = p.factEntities(f, named)
			typed++
		}
		recs = append(recs, rec)
	}
	if werr := repo.CommitEntityTyping(ctx, recs); werr != nil {
		log.Warn().Err(werr).Msg("entity typing: could not write the result")
		return 0, byTurn
	}
	return typed, byTurn
}

// factEntities turns the names the model found in a fact into entity rows and links. A name of
// the principal is not an entity: it makes the principal a side of the fact's links.
func (p *ConsolidationPipeline) factEntities(f db.EntityFact, named []EntityName) ([]db.Entity, []db.EntityLink) {
	principal := principalSubjects[db.EntityKey(f.Subject)] || p.isPrincipalName(f.Subject)
	var entities []db.Entity
	var from []db.EntityLink
	var places []string
	for _, n := range named {
		key := db.EntityKey(n.Name)
		if key == "" {
			continue
		}
		if p.isPrincipalName(n.Name) {
			principal = true
			continue
		}
		switch strings.ToLower(n.Type) {
		case entityPerson, entityOrganization:
			entities = append(entities, db.Entity{Table: db.EntityTableContact, Key: key, Name: strings.TrimSpace(n.Name)})
			from = append(from, db.EntityLink{FromTable: db.EntityTableContact, FromKey: key})
		case entityPlace:
			entities = append(entities, db.Entity{Table: db.EntityTablePlace, Key: key, Name: strings.TrimSpace(n.Name)})
			places = append(places, key)
		}
	}
	if principal {
		from = append(from, db.EntityLink{FromTable: db.EntityTablePrincipal, FromKey: db.EntityTablePrincipal})
	}
	var links []db.EntityLink
	for _, src := range from {
		for _, place := range places {
			links = append(links, db.EntityLink{FromTable: src.FromTable, FromKey: src.FromKey,
				Relation: strings.TrimSpace(f.Relation), PlaceKey: place})
		}
	}
	return entities, links
}

// isPrincipalName is true when every word of name is a word of the principal's names, so "Jon.Machen"
// and "Machen, Jonathan" are the principal, and "Ashley Machen" is not.
func (p *ConsolidationPipeline) isPrincipalName(name string) bool {
	known := map[string]bool{}
	for _, n := range p.PrincipalNames {
		for _, w := range nameWords(n) {
			known[w] = true
		}
	}
	words := nameWords(name)
	for _, w := range words {
		if !known[w] {
			return false
		}
	}
	return len(words) > 0
}

func nameWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

// EntityTypingText is the user message of an entity typing request: one fact on each line.
func EntityTypingText(facts []db.EntityFact) string {
	var b strings.Builder
	for _, f := range facts {
		fmt.Fprintf(&b, "%s\t%s\n", f.FactID, strings.Join(strings.Fields(f.Sentence), " "))
	}
	return b.String()
}

// EntityName is one name the model found in a fact.
type EntityName struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// ParseEntityReply reads an entity typing reply: the names of each fact, by fact id. A code fence
// or prose around the JSON object is accepted, as for fact extraction.
func ParseEntityReply(content string) (map[string][]EntityName, bool) {
	var out struct {
		Facts []struct {
			ID    string       `json:"id"`
			Names []EntityName `json:"names"`
		} `json:"facts"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(content)), &out) != nil {
		m := factReplyObject.FindString(content)
		if m == "" || json.Unmarshal([]byte(m), &out) != nil {
			return nil, false
		}
	}
	names := make(map[string][]EntityName, len(out.Facts))
	for _, f := range out.Facts {
		names[strings.TrimSpace(f.ID)] = f.Names
	}
	return names, true
}
