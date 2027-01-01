package memory

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/rs/zerolog/log"

	"roboticus/internal/db"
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
The assistant is not a name: do not list it.
Lines starting with "Known: " are names memory already holds. People have nicknames: when a name
in a fact is another form of a known name (a nickname, a short or full form, a handle such as
"jon.machen"), add "same_as" with the known name as written there. For a name of the principal,
add "same_as":"the principal".
Return only JSON, with no other text:
{"facts":[{"id":"...","names":[{"name":"...","type":"person|organization|place","same_as":"... or omit"}]}]}
Give every fact, with "names":[] when the sentence states no name.`

// Entity types in the reply.
const (
	entityPerson       = "person"
	entityOrganization = "organization"
	entityPlace        = "place"
)

// principalSubjects are the fact subjects that mean the principal, before the principal's names.
var principalSubjects = map[string]bool{"principal": true, "the principal": true, "i": true, "we": true, "user": true, "the user": true}

// assistantNames are the names that mean the assistant. The prompt says not to list it, but the
// model does (store copy, 2026-12-10), and the assistant is never a contact.
var assistantNames = map[string]bool{"assistant": true, "the assistant": true}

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
	maxRequests := cfg.UnitsPerRun
	for request := 0; typed < cfg.UnitsPerRun && request < maxRequests; request++ {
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
			notePhase(ctx, phaseEntitiesName, typed, consolidationYieldedRestReason)
			return typed
		}
		n, yielded, commitFailed := p.typeEntities(ctx, repo, facts)
		typed += n
		if yielded {
			notePhase(ctx, phaseEntitiesName, typed, consolidationYieldedCancelReason)
			return typed
		}
		if commitFailed {
			notePhase(ctx, phaseEntitiesName, typed, "could not commit entity typing result")
			return typed
		}
	}
	return typed
}

// typeEntities sends one request for facts, writes what it finds and records the result.
func (p *ConsolidationPipeline) typeEntities(ctx context.Context, repo *db.FactRepository, facts []db.EntityFact) (typed int, yielded bool, commitFailed bool) {
	cfg := p.FactExtraction
	known, kerr := repo.KnownEntities(ctx, cfg.EntityKnownNames)
	if kerr != nil {
		log.Warn().Err(kerr).Msg("entity typing: could not read known names; sending none")
	}
	var call FactCall
	var err error
	start := time.Now()
	byTurn := p.yieldingCall(ctx, cfg.TurnPoll, func(reqCtx context.Context) {
		call, err = p.FactExtractor.ExtractFacts(reqCtx, FactRequest{
			System: EntityTypingPrompt, User: EntityTypingText(facts, p.PrincipalNames) + knownBlock(known), MaxTokens: cfg.MaxTokens,
			Caller: "memory_entity_typing",
		})
	})
	millis := time.Since(start).Milliseconds()
	names, parsed := ParseEntityReply(call.Response)
	r := entityResolver{p: p, repo: repo, known: known}
	recs := make([]db.EntityTypingRecord, 0, len(facts))
	for _, f := range facts {
		rec := db.EntityTypingRecord{FactID: f.FactID, At: f.At, Attempts: f.Attempts + 1, Model: call.Model,
			Request: recordedEntityRequest(call.Request, knownBlock(known)), Response: call.Response, Millis: millis}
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
			rec.Entities, rec.Links, rec.Aliases = r.factEntities(ctx, f, named)
			typed++
		}
		recs = append(recs, rec)
	}
	if werr := repo.CommitEntityTyping(ctx, recs); werr != nil {
		log.Warn().Err(werr).Msg("entity typing: could not write the result")
		return 0, byTurn, true
	}
	return typed, byTurn, false
}

// entityResolver maps the names of a reply to the entities memory holds.
type entityResolver struct {
	p     *ConsolidationPipeline
	repo  *db.FactRepository
	known []db.Entity
	// batch holds the entities this request already resolved, so two facts of one request that
	// name a new entity agree on it before it is written.
	batch map[string]db.Entity
}

// resolved is one name of a fact after resolution.
type resolved struct {
	entity    db.Entity
	principal bool
	alias     *db.EntityAlias
}

// resolve maps a name to its entity. In order: a name of the principal (memory.principal_names, or
// the model says it is the principal); a name memory holds (an alias, a contact or a place, in the
// table it is already in: one table for each name); a known name the model says it is another form
// of (a nickname, a short or full form, a handle), which records the alias; else a new entity of
// the type the model gave.
func (r *entityResolver) resolve(ctx context.Context, n EntityName) (resolved, bool) {
	key := db.EntityKey(n.Name)
	if key == "" {
		return resolved{}, false
	}
	same := db.EntityKey(n.SameAs)
	if principalSubjects[key] || r.p.isPrincipalName(n.Name) {
		return resolved{principal: true}, true
	}
	if assistantNames[key] {
		return resolved{}, false
	}
	toPrincipal := same == principalSameAs || r.p.isPrincipalName(n.SameAs)
	if toPrincipal && strings.EqualFold(n.Type, entityPerson) {
		// The model may not bind a name to the principal on its own: the name must share a word,
		// or the start of one, with memory.principal_names ("Jon" for "Jonathan"). A nickname with
		// no such link ("Bob" for "Robert") goes in memory.principal_names. A rejected name is not
		// stored, because the model took it for the principal. The principal is a person, so a
		// place or an organization the model binds to the principal keeps its own type.
		return resolved{principal: true}, namesResemble(n.Name, r.p.PrincipalNames...)
	}
	if e, ok := r.batch[key]; ok {
		return resolved{entity: e}, true
	}
	if e, ok, err := r.repo.LookupEntity(ctx, key); err == nil && ok {
		e.Name = cleanEntityName(n.Name)
		return r.keep(key, resolved{entity: e}), true
	}
	if same != "" && same != key && !toPrincipal {
		for _, k := range r.known {
			// An alias folds a name into another for good, so the model's word is not enough: the
			// names must share a word or its start ("Ashley Machen" and "Ashley"). Funchal is not
			// Madeira (store copy, 2026-12-10); it stays an entity of its own.
			if (db.EntityKey(k.Name) == same || k.Key == same) && namesResemble(n.Name, k.Name) {
				alias := db.EntityAlias{Table: k.Table, AliasKey: key, AliasName: cleanEntityName(n.Name), EntityKey: k.Key}
				return r.keep(key, resolved{entity: k, alias: &alias}), true
			}
		}
	}
	table := ""
	switch strings.ToLower(n.Type) {
	case entityPerson, entityOrganization:
		table = db.EntityTableContact
	case entityPlace:
		table = db.EntityTablePlace
	default:
		return resolved{}, false
	}
	return r.keep(key, resolved{entity: db.Entity{Table: table, Key: key, Name: cleanEntityName(n.Name)}}), true
}

func (r *entityResolver) keep(key string, res resolved) resolved {
	if r.batch == nil {
		r.batch = map[string]db.Entity{}
	}
	r.batch[key] = res.entity
	return res
}

// principalSameAs is the same_as value of a name of the principal.
const principalSameAs = "the principal"

// factEntities turns the names the model found in a fact into entity rows, aliases and links. A
// link goes from the fact's subject (a contact, or the principal) to each place the fact names:
// "Jonathan is traveling on easyJet flight EZS1468 to Geneva" links the principal to Geneva, not
// easyJet.
func (r *entityResolver) factEntities(ctx context.Context, f db.EntityFact, named []EntityName) ([]db.Entity, []db.EntityLink, []db.EntityAlias) {
	subjectKey := db.EntityKey(f.Subject)
	var from *db.EntityLink
	if principalSubjects[subjectKey] || r.p.isPrincipalName(f.Subject) {
		from = &db.EntityLink{FromTable: db.EntityTablePrincipal, FromKey: db.EntityTablePrincipal}
	}
	var entities []db.Entity
	var aliases []db.EntityAlias
	var places []string
	for _, n := range named {
		res, ok := r.resolve(ctx, n)
		if !ok {
			continue
		}
		isSubject := db.EntityKey(n.Name) == subjectKey
		if res.principal {
			if isSubject {
				from = &db.EntityLink{FromTable: db.EntityTablePrincipal, FromKey: db.EntityTablePrincipal}
			}
			continue
		}
		entities = append(entities, res.entity)
		if res.alias != nil {
			aliases = append(aliases, *res.alias)
		}
		switch {
		case res.entity.Table == db.EntityTablePlace:
			places = append(places, res.entity.Key)
		case isSubject && from == nil:
			from = &db.EntityLink{FromTable: db.EntityTableContact, FromKey: res.entity.Key}
		}
	}
	var links []db.EntityLink
	if from != nil {
		for _, place := range places {
			links = append(links, db.EntityLink{FromTable: from.FromTable, FromKey: from.FromKey,
				Relation: strings.TrimSpace(f.Relation), PlaceKey: place})
		}
	}
	return entities, links, aliases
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

// knownLinePrefix marks a name memory already holds in an entity typing request.
const knownLinePrefix = "Known: "

// EntityTypingText is the user message of an entity typing request without the known names: one
// fact on each line, then the principal's names. knownBlock follows it.
func EntityTypingText(facts []db.EntityFact, principalNames []string) string {
	var b strings.Builder
	for _, f := range facts {
		fmt.Fprintf(&b, "%s\t%s\n", f.FactID, strings.Join(strings.Fields(f.Sentence), " "))
	}
	if len(principalNames) > 0 {
		fmt.Fprintf(&b, "%s%s (person): %s\n", knownLinePrefix, principalSameAs, strings.Join(principalNames, ", "))
	}
	return b.String()
}

// EntityName is one name the model found in a fact.
type EntityName struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	SameAs string `json:"same_as,omitempty"`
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

// namesResemble is true when a word of name is a word of one of others, or the start of one ("Jon"
// and "Jonathan").
func namesResemble(name string, others ...string) bool {
	for _, w := range nameWords(name) {
		for _, n := range others {
			for _, pw := range nameWords(n) {
				if strings.HasPrefix(pw, w) || strings.HasPrefix(w, pw) {
					return true
				}
			}
		}
	}
	return false
}

// cleanEntityName is a name as it is stored and as a request lists it: no control characters, so
// a name cannot start a new line of the request, and single spaces.
func cleanEntityName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, name)
	return strings.Join(strings.Fields(name), " ")
}

// knownBlock is the part of an entity typing request that lists the names memory holds.
func knownBlock(known []db.Entity) string {
	var b strings.Builder
	for _, k := range known {
		kind := entityPlace
		if k.Table == db.EntityTableContact {
			kind = "person or organization"
		}
		fmt.Fprintf(&b, "%s%s (%s)\n", knownLinePrefix, cleanEntityName(k.Name), kind)
	}
	return b.String()
}

// recordedEntityRequest is the request as the typing log keeps it: the known names are replaced by
// their sha256. They come from other sessions, and a log row goes only with its own session, so a
// deleted session's names must not stay in the rows of other sessions. The hash still shows
// whether two requests sent the same list.
func recordedEntityRequest(request, block string) string {
	if block == "" {
		return request
	}
	sum := sha256.Sum256([]byte(block))
	enc, _ := json.Marshal(block)
	escaped := strings.Trim(string(enc), `"`)
	if !strings.Contains(request, escaped) {
		// Fail closed: keep no request rather than one that may hold other sessions' names.
		return "request not kept: the known names could not be removed from it"
	}
	return strings.Replace(request, escaped, "known names sha256:"+hex.EncodeToString(sum[:]), 1)
}
