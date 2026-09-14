package productknowledge

import (
	"encoding/json"
	"os/exec"
	"sort"
	"strings"
	"testing"
)

// KOP-95 (#329): prove the agent can EXPLAIN every element of its own configuration, not merely that the
// reference documenting them exists and is current.
//
// The precondition was already met and gated: docs/CONFIG.md is generated from core.Config, every
// field carries an authored doc-comment, and drift, lint and determinism checks each hold it there.
// None of that asks the agent anything. This does, at the layer where the answer is either
// obtainable or it is not.
//
// WHAT THIS PROVES, precisely: for every field, the agent's OWN retrieval path returns a passage
// that states that field's facts. That is the necessary condition for an explanation — a field the
// retrieval cannot surface is one the agent cannot explain, whatever model is driving. It is not
// the sufficient condition: whether the model then composes a correct answer is a judgment question
// graded by the model tier, and this deliberately does not claim to settle it.
//
// It is also what caught the defect. The tool returned a BIBLIOGRAPHY — titles and paths — for the
// pack's entire life, with the content sitting in an embedded filesystem no tool could open. Every
// substrate gate was green and the capability was zero.

// configField is one row of the generated field manifest (cmd/gen-config-doc -fields-json).
type configField struct {
	TOMLPath   string `json:"toml_path"`
	DisplayKey string `json:"display_key"`
	Section    string `json:"section"`
	Purpose    string `json:"purpose"`
	Type       string `json:"type"`
	HasDoc     bool   `json:"has_doc"`
}

// loadConfigFields runs the generator that already enumerates every field, so the gate walks the
// SAME manifest the reference is built from. A hand-maintained list here would be a second
// enumeration free to drift from the first, which is the defect class this repo keeps closing.
func loadConfigFields(t *testing.T) []configField {
	t.Helper()
	out, err := exec.Command("go", "run", "../../cmd/gen-config-doc", "-fields-json").Output()
	if err != nil {
		t.Fatalf("enumerate config fields: %v", err)
	}
	var fields []configField
	if err := json.Unmarshal(out, &fields); err != nil {
		t.Fatalf("parse field manifest: %v", err)
	}
	if len(fields) == 0 {
		t.Fatal("field manifest is empty: the enumeration this gate walks produced nothing")
	}
	return fields
}

// THE GATE. Every configuration field must be retrievable through the agent's own product-knowledge
// path, with a passage that names it. Coverage is reported as a number and every miss is named,
// because a score without a work list is not actionable.
func TestEveryConfigFieldIsRetrievable(t *testing.T) {
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatalf("product knowledge service: %v", err)
	}
	fields := loadConfigFields(t)

	var misses []string
	for _, f := range fields {
		answer := svc.SourceSummaryFor(f.TOMLPath, 5)
		// The retrieved passage must NAME the field. Anything less and the agent is holding
		// adjacent prose it would have to guess from, which is the confabulation the pack exists
		// to prevent.
		if !strings.Contains(strings.ToLower(answer), strings.ToLower(f.DisplayKey)) {
			misses = append(misses, f.TOMLPath)
		}
	}
	sort.Strings(misses)

	covered := len(fields) - len(misses)
	t.Logf("config explainability: %d/%d fields retrievable (%.1f%%)",
		covered, len(fields), 100*float64(covered)/float64(len(fields)))
	if len(misses) > 0 {
		t.Errorf("%d of %d configuration fields cannot be retrieved through the agent's own "+
			"product-knowledge path, so the agent cannot explain them:\n  %s\n\n"+
			"Every field must be answerable from the embedded pack. A field the retrieval cannot "+
			"surface is one the agent will either decline or answer from memory.",
			len(misses), len(fields), strings.Join(misses, "\n  "))
	}
}

// The retrieved passage must carry the field's SUBSTANCE, not merely its name. A row naming the
// field but stating nothing about it would satisfy a name check and explain nothing, which is the
// same shape as the bibliography this replaced.
func TestRetrievedPassagesCarryTheFieldsFacts(t *testing.T) {
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatalf("product knowledge service: %v", err)
	}
	// A spread across sections, including the fields added this cycle, so the check is not
	// anchored to one well-formed corner of the reference.
	for _, key := range []string{
		"agent.autonomy_max_react_turns",
		"mechanic.disk_capture_stray_max_age_hours",
		"mechanic.disk_orphan_profile_min_idle_hours",
		"wallet.balance_poll_seconds",
		"server.bind",
	} {
		answer := svc.SourceSummaryFor(key, 5)
		bare := key
		if _, tail, found := strings.Cut(key, "."); found {
			bare = tail
		}
		if !strings.Contains(strings.ToLower(answer), strings.ToLower(bare)) {
			t.Errorf("%s: the retrieved passage never names the field:\n%s", key, answer)
			continue
		}
		// The generated reference states each field as a table row carrying its type and default.
		// A passage without one is prose ABOUT the area, not the field's own facts.
		if !strings.Contains(answer, "|") {
			t.Errorf("%s: retrieved prose but not the reference row that states its type and default:\n%s", key, answer)
		}
	}
}

// THE HONEST-REFUSAL CASE (KOP-95 (#329) explicitly requires it). A question genuinely outside the
// configuration must come back as "no source", never as a confident passage about something else.
// Retrieval that always returns its best guess trains exactly the confabulation this prevents.
func TestOutOfPurviewQueryReturnsNoSourceRatherThanAGuess(t *testing.T) {
	svc, err := NewServiceFromCandidates(CandidateRoots(""))
	if err != nil {
		t.Fatalf("product knowledge service: %v", err)
	}
	for _, query := range []string{
		"quantum.entanglement_threshold",
		"how do I fold a paper crane",
	} {
		answer := svc.SourceSummaryFor(query, 5)
		if !strings.Contains(answer, "no matching source") && !strings.Contains(answer, "not matched closely enough") {
			t.Errorf("%q: expected an honest no-source answer, got:\n%s", query, answer)
		}
	}
}
