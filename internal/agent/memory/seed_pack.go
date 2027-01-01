package memory

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"roboticus/internal/db"
	"roboticus/internal/redact"
)

// Seed pack trust levels (Dreaming Plan Phase 2 item 5 / Decision B).
const (
	SeedTrustOperator = "operator"
	SeedTrustOutside  = "outside"
)

// SeedPreviewAction describes what lending one entry of a seed pack will do.
const (
	SeedActionAdd           = "add"
	SeedActionUpdate        = "update"
	SeedActionSkipLocalWins = "skip_local_wins"
)

// SeedPack is the structured YAML schema for human-authored expert knowledge packs (Decision E).
type SeedPack struct {
	ID          string          `yaml:"id" json:"id"`
	Version     string          `yaml:"version" json:"version"`
	Author      string          `yaml:"author" json:"author"`
	Trust       string          `yaml:"trust" json:"trust"`
	Description string          `yaml:"description" json:"description,omitempty"`
	Facts       []SeedFact      `yaml:"facts" json:"facts,omitempty"`
	Lessons     []SeedLesson    `yaml:"lessons" json:"lessons,omitempty"`
	Procedures  []SeedProcedure `yaml:"procedures" json:"procedures,omitempty"`
	Questions   []SeedQuestion  `yaml:"questions" json:"questions,omitempty"`
}

// SeedFact is one typed semantic fact in a seed pack.
type SeedFact struct {
	Key      string `yaml:"key" json:"key"`
	Category string `yaml:"category" json:"category,omitempty"`
	Value    string `yaml:"value" json:"value"`
}

// SeedLesson is one domain lesson ("when X happens, do Y, because Z") in a seed pack.
type SeedLesson struct {
	Key       string `yaml:"key" json:"key"`
	Situation string `yaml:"situation" json:"situation"`
	Mistake   string `yaml:"mistake" json:"mistake,omitempty"`
	Lesson    string `yaml:"lesson" json:"lesson"`
	Quote     string `yaml:"quote" json:"quote,omitempty"`
	Class     string `yaml:"class" json:"class,omitempty"`
}

// SeedProcedure is one named workflow/procedure in a seed pack.
type SeedProcedure struct {
	Name  string `yaml:"name" json:"name"`
	Steps string `yaml:"steps" json:"steps"`
}

// SeedQuestion is an expert-authored recall verification case shipped with the pack (Scenario S3).
type SeedQuestion struct {
	Question string `yaml:"question" json:"question"`
	Expected string `yaml:"expected" json:"expected"`
}

// SeedValidationError collects actionable, human-readable validation issues for a seed pack.
type SeedValidationError struct {
	Issues []string
}

func (e *SeedValidationError) Error() string {
	return "invalid seed pack:\n- " + strings.Join(e.Issues, "\n- ")
}

var seedPackIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

// ParseSeedPack decodes a YAML seed pack strictly (rejecting unknown fields) and validates it.
func ParseSeedPack(data []byte) (*SeedPack, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return nil, &SeedValidationError{Issues: []string{"pack file is empty"}}
	}
	var pack SeedPack
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&pack); err != nil {
		return nil, fmt.Errorf("parse seed pack YAML: %w", err)
	}
	normalizeSeedPack(&pack)
	if err := ValidateSeedPack(&pack); err != nil {
		return nil, err
	}
	return &pack, nil
}

func normalizeSeedPack(p *SeedPack) {
	p.ID = strings.TrimSpace(p.ID)
	p.Version = strings.TrimSpace(p.Version)
	p.Author = strings.TrimSpace(p.Author)
	p.Trust = strings.TrimSpace(strings.ToLower(p.Trust))
	p.Description = strings.TrimSpace(p.Description)
	for i := range p.Facts {
		p.Facts[i].Key = strings.TrimSpace(p.Facts[i].Key)
		p.Facts[i].Category = strings.TrimSpace(p.Facts[i].Category)
		if p.Facts[i].Category == "" {
			p.Facts[i].Category = "fact"
		}
		p.Facts[i].Value = strings.TrimSpace(p.Facts[i].Value)
	}
	for i := range p.Lessons {
		p.Lessons[i].Key = strings.TrimSpace(p.Lessons[i].Key)
		p.Lessons[i].Situation = strings.TrimSpace(p.Lessons[i].Situation)
		p.Lessons[i].Mistake = strings.TrimSpace(p.Lessons[i].Mistake)
		p.Lessons[i].Lesson = strings.TrimSpace(p.Lessons[i].Lesson)
		p.Lessons[i].Quote = strings.TrimSpace(p.Lessons[i].Quote)
		p.Lessons[i].Class = strings.TrimSpace(p.Lessons[i].Class)
	}
	for i := range p.Procedures {
		p.Procedures[i].Name = strings.TrimSpace(p.Procedures[i].Name)
		p.Procedures[i].Steps = strings.TrimSpace(p.Procedures[i].Steps)
	}
	for i := range p.Questions {
		p.Questions[i].Question = strings.TrimSpace(p.Questions[i].Question)
		p.Questions[i].Expected = strings.TrimSpace(p.Questions[i].Expected)
	}
}

// ValidateSeedPack checks every required field, trust level, and uniqueness invariant.
func ValidateSeedPack(p *SeedPack) error {
	issues := validateSeedPackHeader(p)
	issues = append(issues, validateSeedFacts(p.Facts)...)
	issues = append(issues, validateSeedLessons(p.Lessons)...)
	issues = append(issues, validateSeedProcedures(p.Procedures)...)
	issues = append(issues, validateSeedQuestions(p.Questions)...)

	if len(issues) > 0 {
		return &SeedValidationError{Issues: issues}
	}
	return nil
}

func validateSeedPackHeader(p *SeedPack) []string {
	var issues []string
	if p.ID == "" {
		issues = append(issues, "id is required (lowercase slug, e.g. swiss-vat-expert)")
	} else if !seedPackIDPattern.MatchString(p.ID) {
		issues = append(issues, fmt.Sprintf("id %q must match ^[a-z0-9][a-z0-9._-]{0,63}$", p.ID))
	}
	if p.Version == "" {
		issues = append(issues, "version is required (e.g. 1.0.0)")
	}
	if p.Author == "" {
		issues = append(issues, "author is required")
	}
	if p.Trust != SeedTrustOperator && p.Trust != SeedTrustOutside {
		issues = append(issues, fmt.Sprintf("trust must be %q or %q, got %q", SeedTrustOperator, SeedTrustOutside, p.Trust))
	}
	if len(p.Facts)+len(p.Lessons)+len(p.Procedures) == 0 {
		issues = append(issues, "pack must define at least one fact, lesson, or procedure")
	}
	return issues
}

func validateSeedFacts(facts []SeedFact) []string {
	var issues []string
	seen := map[string]bool{}
	for i, f := range facts {
		if f.Key == "" {
			issues = append(issues, fmt.Sprintf("facts[%d]: key is required", i))
		}
		if f.Value == "" {
			issues = append(issues, fmt.Sprintf("facts[%d] (%s): value is required", i, f.Key))
		}
		k := f.Category + "|" + f.Key
		if f.Key != "" && seen[k] {
			issues = append(issues, fmt.Sprintf("facts[%d]: duplicate (category=%q, key=%q)", i, f.Category, f.Key))
		}
		seen[k] = true
	}
	return issues
}

func validateSeedLessons(lessons []SeedLesson) []string {
	var issues []string
	seen := map[string]bool{}
	for i, l := range lessons {
		if l.Key == "" {
			issues = append(issues, fmt.Sprintf("lessons[%d]: key is required", i))
		}
		if l.Situation == "" {
			issues = append(issues, fmt.Sprintf("lessons[%d] (%s): situation is required", i, l.Key))
		}
		if l.Lesson == "" {
			issues = append(issues, fmt.Sprintf("lessons[%d] (%s): lesson is required", i, l.Key))
		}
		if l.Key != "" && seen[l.Key] {
			issues = append(issues, fmt.Sprintf("lessons[%d]: duplicate key %q", i, l.Key))
		}
		seen[l.Key] = true
	}
	return issues
}

func validateSeedProcedures(procs []SeedProcedure) []string {
	var issues []string
	seen := map[string]bool{}
	for i, pr := range procs {
		if pr.Name == "" {
			issues = append(issues, fmt.Sprintf("procedures[%d]: name is required", i))
		}
		if pr.Steps == "" {
			issues = append(issues, fmt.Sprintf("procedures[%d] (%s): steps is required", i, pr.Name))
		}
		if pr.Name != "" && seen[pr.Name] {
			issues = append(issues, fmt.Sprintf("procedures[%d]: duplicate name %q", i, pr.Name))
		}
		seen[pr.Name] = true
	}
	return issues
}

func validateSeedQuestions(questions []SeedQuestion) []string {
	var issues []string
	for i, q := range questions {
		if q.Question == "" {
			issues = append(issues, fmt.Sprintf("questions[%d]: question is required", i))
		}
		if q.Expected == "" {
			issues = append(issues, fmt.Sprintf("questions[%d]: expected answer is required", i))
		}
	}
	return issues
}

// SeedPreviewItem describes what one entry in a seed pack will become when lent.
type SeedPreviewItem struct {
	Kind        string `json:"kind"` // "fact" | "lesson" | "procedure"
	Key         string `json:"key"`
	TargetTable string `json:"target_table"`
	Action      string `json:"action"` // "add" | "update" | "skip_local_wins"
	Detail      string `json:"detail"`
	PriorID     string `json:"prior_id,omitempty"`
}

// SeedPreview is the dry-run plan computed before writing any rows to memory.
type SeedPreview struct {
	PackID    string            `json:"pack_id"`
	Version   string            `json:"version"`
	Author    string            `json:"author"`
	Trust     string            `json:"trust"`
	Items     []SeedPreviewItem `json:"items"`
	Added     int               `json:"added"`
	Updated   int               `json:"updated"`
	Skipped   int               `json:"skipped"`
	Questions int               `json:"questions"`
}

// PreviewSeedPack inspects the store and computes what lending pack would add, update, or skip
// (learned rows always win over seeded rows). Writes nothing.
func PreviewSeedPack(ctx context.Context, store *db.Store, pack *SeedPack) (*SeedPreview, error) {
	if store == nil {
		return nil, errors.New("seed pack preview: store unavailable")
	}
	repo := db.NewSeedPackRepository(store)
	prev := &SeedPreview{
		PackID:    pack.ID,
		Version:   pack.Version,
		Author:    pack.Author,
		Trust:     pack.Trust,
		Questions: len(pack.Questions),
	}

	for _, f := range pack.Facts {
		existingID, ownedByPack, err := repo.SemanticTargetState(ctx, pack.ID, f.Category, f.Key)
		if err != nil {
			return nil, fmt.Errorf("preview fact %s/%s: %w", f.Category, f.Key, err)
		}
		item := SeedPreviewItem{
			Kind:        "fact",
			Key:         f.Category + "/" + f.Key,
			TargetTable: "semantic_memory",
			PriorID:     existingID,
		}
		switch {
		case existingID == "":
			item.Action = SeedActionAdd
			item.Detail = "insert new semantic fact"
			prev.Added++
		case ownedByPack:
			item.Action = SeedActionUpdate
			item.Detail = "supersede earlier version from this pack"
			prev.Updated++
		default:
			item.Action = SeedActionSkipLocalWins
			item.Detail = "skipped: locally learned fact already exists and wins over seed pack"
			prev.Skipped++
		}
		prev.Items = append(prev.Items, item)
	}

	for _, l := range pack.Lessons {
		existingID, _, err := repo.LessonTargetState(ctx, pack.ID, l.Key)
		if err != nil {
			return nil, fmt.Errorf("preview lesson %s: %w", l.Key, err)
		}
		item := SeedPreviewItem{
			Kind:        "lesson",
			Key:         l.Key,
			TargetTable: "lesson_memory",
			PriorID:     existingID,
		}
		if existingID == "" {
			item.Action = SeedActionAdd
			item.Detail = "insert new lesson"
			prev.Added++
		} else {
			item.Action = SeedActionUpdate
			item.Detail = "update existing lesson from this pack"
			prev.Updated++
		}
		prev.Items = append(prev.Items, item)
	}

	for _, pr := range pack.Procedures {
		existingID, ownedByPack, err := repo.ProcedureTargetState(ctx, pack.ID, pr.Name)
		if err != nil {
			return nil, fmt.Errorf("preview procedure %s: %w", pr.Name, err)
		}
		item := SeedPreviewItem{
			Kind:        "procedure",
			Key:         pr.Name,
			TargetTable: "procedural_memory",
			PriorID:     existingID,
		}
		switch {
		case existingID == "":
			item.Action = SeedActionAdd
			item.Detail = "insert new procedure"
			prev.Added++
		case ownedByPack:
			item.Action = SeedActionUpdate
			item.Detail = "update existing procedure from this pack"
			prev.Updated++
		default:
			item.Action = SeedActionSkipLocalWins
			item.Detail = "skipped: locally learned procedure already exists and wins over seed pack"
			prev.Skipped++
		}
		prev.Items = append(prev.Items, item)
	}

	return prev, nil
}

// LendSeedPack applies a validated seed pack to the store with pack provenance.
// Locally learned rows are never overwritten; outside packs are framed as outside-author data.
func LendSeedPack(ctx context.Context, store *db.Store, pack *SeedPack) (*SeedPreview, error) {
	prev, err := PreviewSeedPack(ctx, store, pack)
	if err != nil {
		return nil, err
	}

	provenance := string(ProvenanceAsserted)
	if pack.Trust == SeedTrustOutside {
		provenance = string(ProvenanceObserved)
	}
	sourceLabel := fmt.Sprintf("seed:%s@%s (%s)", pack.ID, pack.Version, pack.Author)

	itemByKindKey := make(map[string]SeedPreviewItem, len(prev.Items))
	for _, it := range prev.Items {
		itemByKindKey[it.Kind+"|"+it.Key] = it
	}

	var facts []db.SeedFactWrite
	for _, f := range pack.Facts {
		k := f.Category + "/" + f.Key
		it := itemByKindKey["fact|"+k]
		if it.Action == SeedActionSkipLocalWins {
			continue
		}
		val, _ := redact.Credentials(f.Value)
		if pack.Trust == SeedTrustOutside {
			val = fmt.Sprintf("Outside text from seed pack %q by %s: %s", pack.ID, pack.Author, val)
		}
		facts = append(facts, db.SeedFactWrite{
			EntryKey:    k,
			Category:    f.Category,
			Key:         f.Key,
			Value:       val,
			Provenance:  provenance,
			SourceLabel: sourceLabel,
			PriorID:     it.PriorID,
		})
	}

	var lessons []db.SeedLessonWrite
	for _, l := range pack.Lessons {
		sit, _ := redact.Credentials(l.Situation)
		mis, _ := redact.Credentials(l.Mistake)
		les, _ := redact.Credentials(l.Lesson)
		quo, _ := redact.Credentials(l.Quote)
		if quo == "" {
			quo = fmt.Sprintf("Seed pack %s@%s (%s)", pack.ID, pack.Version, pack.Author)
		}
		lessons = append(lessons, db.SeedLessonWrite{
			EntryKey:  l.Key,
			Situation: sit,
			Mistake:   mis,
			Lesson:    les,
			Quote:     quo,
			Class:     l.Class,
		})
	}

	var procedures []db.SeedProcedureWrite
	for _, pr := range pack.Procedures {
		it := itemByKindKey["procedure|"+pr.Name]
		if it.Action == SeedActionSkipLocalWins {
			continue
		}
		steps, _ := redact.Credentials(pr.Steps)
		procedures = append(procedures, db.SeedProcedureWrite{
			EntryKey:   pr.Name,
			Name:       pr.Name,
			Steps:      steps,
			Provenance: provenance,
		})
	}

	loan := db.SeedPackLoan{
		ID:          pack.ID,
		Version:     pack.Version,
		Author:      pack.Author,
		Trust:       pack.Trust,
		Description: pack.Description,
	}
	if err := db.NewSeedPackRepository(store).CommitLend(ctx, loan, facts, lessons, procedures); err != nil {
		return nil, fmt.Errorf("lend seed pack %s: %w", pack.ID, err)
	}
	return prev, nil
}

// WithdrawSeedPack retires all active pack-owned rows that were not superseded locally,
// keeping the loan audit record in seed_pack_loans.
func WithdrawSeedPack(ctx context.Context, store *db.Store, packID string) (db.SeedWithdrawResult, error) {
	if store == nil {
		return db.SeedWithdrawResult{}, errors.New("seed pack withdraw: store unavailable")
	}
	packID = strings.TrimSpace(packID)
	repo := db.NewSeedPackRepository(store)
	loan, err := repo.GetLoan(ctx, packID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.SeedWithdrawResult{}, fmt.Errorf("seed pack %q has never been lent to this instance", packID)
	}
	if err != nil {
		return db.SeedWithdrawResult{}, err
	}
	if loan.Status == "withdrawn" && loan.ActiveCount == 0 {
		return db.SeedWithdrawResult{PackID: packID}, nil
	}
	return repo.WithdrawPack(ctx, packID)
}

// ListSeedPackLoans returns all lent and withdrawn packs recorded in this store.
func ListSeedPackLoans(ctx context.Context, store *db.Store) ([]db.SeedPackLoan, error) {
	if store == nil {
		return nil, errors.New("seed pack list: store unavailable")
	}
	return db.NewSeedPackRepository(store).ListLoans(ctx)
}
