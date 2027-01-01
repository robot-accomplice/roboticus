package bundledsidecar

import (
	"go/ast"
	"sort"
	"strings"
	"testing"
)

// ─── the gate ───────────────────────────────────────────────────────────────────────────────────

// TestBundledSidecarContract asserts all nine requirements for every bundled sidecar.
//
// The requirement decides which check runs, never the entry: an entry supplies the symbols and the
// tests, and the gate decides what that means. Nothing here reads a hand-written "satisfied: true",
// because a boolean an author sets is a checklist wearing a gate's clothes.
func TestBundledSidecarContract(t *testing.T) {
	prod := parseTree(t, false)
	tests := parseTree(t, true)

	for _, s := range Bundled {
		for _, req := range Requirements {
			ev, ok := s.Evidence[req]
			if !ok {
				t.Errorf("%s/%s: requirement %s is UNCLASSIFIED. Satisfy it, or record an exemption naming what can drift; "+
					"an unclassified requirement reads exactly like a satisfied one.", s.ID, s.Role, req)
				continue
			}
			t.Run(s.ID+"/"+strings.ReplaceAll(req.String(), " ", "_"), func(t *testing.T) {
				if ev.Kind == Exemption {
					t.Logf("%s/%s [%s]: EXEMPT - %s", s.ID, s.Role, req, ev.Reason)
					return
				}
				if len(ev.Tests) > 0 {
					checkNamedTests(t, tests, s, req, ev.Tests)
				}
				if ev.Kind != Structural {
					return
				}
				switch req {
				case OneName:
					checkOneName(t, prod, s, ev)
				case PinnedArtifact:
					checkPinnedArtifact(t, prod, s, ev)
				case ProvisioningWired, ReadinessProbesEndpoint:
					checkChain(t, prod, s, req, ev)
				case CoherenceValidated:
					checkWired(t, prod, s, ev)
				case MechanicCoverage:
					checkMechanicCoverage(t, prod, s, ev)
				default:
					t.Errorf("%s/%s: requirement %s has no structural check, so Structural evidence cannot be verified for it; "+
						"use a named test or an exemption", s.ID, s.Role, req)
				}
			})
		}
	}
}

// exemptionReasonMarker forces an exemption to state the consequence rather than the excuse. An
// exemption that says only why the work is hard is a shrug; one that names what can drift is a work
// item somebody can pick up.
const exemptionReasonMarker = "WHAT CAN DRIFT"

// exemptionReasonMinLen is the length below which a reason cannot be doing its job. Same idea as
// the boundary registry's falsifiable-reason gate: an unfalsifiable claim is worse than none.
const exemptionReasonMinLen = 200

// TestBundledSidecarRegistry_EveryEntryIsWellFormed rejects an entry that cannot be checked at all:
// a name that is not `bundled-<engine>.cpp`, evidence of a kind whose required fields are empty, or
// an exemption that names no drift. These are the ways an entry can look classified while carrying
// nothing.
func TestBundledSidecarRegistry_EveryEntryIsWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, s := range Bundled {
		key := s.ID + "/" + s.Role
		if seen[key] {
			t.Errorf("duplicate registry entry %q", key)
		}
		seen[key] = true

		// The name rule branches on what the entry actually is. A bundled ENGINE must read as
		// `bundled-<engine>.cpp`, the prefix asserting it came WITH roboticus and is not the
		// operator's own install. An OS-HELPER (OSHelper) must NOT read that way: it ships no bundled
		// engine, so a bundled-<engine>.cpp name would falsely claim one - the exact false attribution
		// the transparency principle forbids. Both are real assertions; neither is a loosening.
		if s.OSHelper {
			if s.Name == "" || strings.HasPrefix(s.Name, "bundled-") || strings.HasSuffix(s.Name, ".cpp") {
				t.Errorf("%s: OS-helper friendly name %q must NOT read as `bundled-<engine>.cpp`. This helper ships no bundled "+
					"engine (the recognizer and model are the OS's), so a bundled-<engine>.cpp name would falsely claim one.", key, s.Name)
			}
		} else if !strings.HasPrefix(s.Name, "bundled-") || !strings.HasSuffix(s.Name, ".cpp") {
			t.Errorf("%s: friendly name %q is not `bundled-<engine>.cpp`. The prefix asserts that this came WITH "+
				"roboticus and is not the operator's own install of the engine; a name that does not say so cannot "+
				"tell the two apart in a transcript or a log line.", key, s.Name)
		}
		for _, req := range Requirements {
			ev, ok := s.Evidence[req]
			if !ok {
				continue // reported by the contract gate itself
			}
			switch ev.Kind {
			case Structural:
				if len(ev.Symbols) == 0 {
					t.Errorf("%s [%s]: Structural evidence with no symbols checks nothing", key, req)
				}
				if ev.Reason != "" {
					t.Errorf("%s [%s]: Structural evidence carries an exemption reason; pick one", key, req)
				}
				if len(ev.Chains) > 0 && req != ProvisioningWired && req != ReadinessProbesEndpoint {
					t.Errorf("%s [%s]: only a chain requirement walks Chains, so these chains are checked by nothing", key, req)
				}
			case NamedTest:
				if len(ev.Tests) == 0 {
					t.Errorf("%s [%s]: NamedTest evidence names no test", key, req)
				}
				if len(ev.Symbols) > 0 || len(ev.Chains) > 0 {
					t.Errorf("%s [%s]: NamedTest evidence carries symbols that nothing checks; make it Structural", key, req)
				}
			case Exemption:
				if len(ev.Symbols) > 0 || len(ev.Chains) > 0 || len(ev.Tests) > 0 {
					t.Errorf("%s [%s]: an exemption cannot also carry evidence", key, req)
				}
				if len(ev.Reason) < exemptionReasonMinLen || !strings.Contains(ev.Reason, exemptionReasonMarker) {
					t.Errorf("%s [%s]: an exemption must say %q and name the consequence, got %d chars: %q",
						key, req, exemptionReasonMarker, len(ev.Reason), ev.Reason)
				}
			default:
				t.Errorf("%s [%s]: evidence has no kind", key, req)
			}
		}
	}
	if len(Bundled) == 0 {
		t.Fatal("the registry is empty; every check in this package would pass vacuously")
	}
}

// supervisorConstructor is how a bundled sidecar becomes a supervised process. Every caller of it is
// a bundled sidecar by definition, whatever its author called it.
const supervisorConstructor = "proc.NewSupervisor"

// TestBundledSidecarRegistry_CoversEverySupervisedSidecar is the enumeration half of the contract:
// it derives the set of bundled sidecars from the TREE and requires each to be in the registry.
//
// Without this the registry is an inventory somebody remembers to update, and a fourth sidecar
// ships obeying none of the nine while this file still reads complete - which is precisely how the
// first three came to differ from each other.
func TestBundledSidecarRegistry_CoversEverySupervisedSidecar(t *testing.T) {
	prod := parseTree(t, false)

	registered := map[string]bool{}
	for _, s := range Bundled {
		for _, sym := range s.Evidence[ProvisioningWired].Symbols {
			registered[sym.String()] = true
		}
	}

	var supervised []string
	for _, f := range prod {
		for _, decl := range f.file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			if calleeNames(fn.Body)[supervisorConstructor] {
				supervised = append(supervised, Symbol{Pkg: f.pkg, Name: qualifiedName(fn)}.String())
			}
		}
	}
	sort.Strings(supervised)
	if len(supervised) == 0 {
		t.Fatalf("no caller of %s found; this enumeration would pass vacuously", supervisorConstructor)
	}

	var unregistered []string
	for _, s := range supervised {
		if !registered[s] {
			unregistered = append(unregistered, s)
		}
	}
	if len(unregistered) > 0 {
		t.Errorf("these supervised sidecars are absent from the bundled-sidecar registry:\n  %s\n\n"+
			"A process roboticus ships and supervises owes all nine requirements. Add it to Bundled with its "+
			"evidence, or record the exemptions it cannot satisfy; shipping one unregistered is how the first "+
			"three came to obey different rules.", strings.Join(unregistered, "\n  "))
	}
	t.Logf("supervised sidecars found in the tree: %s", strings.Join(supervised, ", "))
}

// TestBundledSidecarExemptions_AreReportable proves the exemption set can be read out of the
// registry rather than only out of source comments, and that every reported exemption is a real
// classified entry. What this contract does NOT guarantee has to be as legible as what it does.
func TestBundledSidecarExemptions_AreReportable(t *testing.T) {
	got := Exemptions()
	want := 0
	for _, s := range Bundled {
		for _, req := range Requirements {
			if ev, ok := s.Evidence[req]; ok && ev.Kind == Exemption {
				want++
			}
		}
	}
	if len(got) != want {
		t.Fatalf("Exemptions() returned %d entries, registry holds %d", len(got), want)
	}
	for _, e := range got {
		ev, ok := findSidecar(e.SidecarID, e.Role).Evidence[e.Requirement]
		if !ok || ev.Kind != Exemption || ev.Reason != e.Reason {
			t.Errorf("Exemptions() reported %s/%s [%s] which is not a recorded exemption", e.SidecarID, e.Role, e.Requirement)
		}
	}
	for _, e := range got {
		t.Logf("EXEMPT %s/%s [%s]: %s", e.SidecarID, e.Role, e.Requirement, e.Reason)
	}
}

// structuralEvidenceFloor and exemptionCeiling ratchet the STRENGTH of the contract, because
// Evidence.Kind is author-chosen and every other check here only verifies the shape the author
// picked. Nothing else stops a Structural cell whose symbols stopped resolving from being
// downgraded to a NamedTest pointed at any surviving test, or to an Exemption with a long enough
// reason - and the gate would stay green while the contract quietly guaranteed less. Same mechanism
// as TestSlopRatchet_LintSuppressionsDoNotGrow: today's numbers are the ceiling, and moving one is a
// deliberate edit that shows up in review rather than a side effect of weakening a cell.
const (
	structuralEvidenceFloor = 21
	exemptionCeiling        = 2
)

// TestBundledSidecarEvidence_StrengthDoesNotRegress fails when the registry starts asserting less
// than it does today: fewer source-checked cells, or more admitted exemptions.
func TestBundledSidecarEvidence_StrengthDoesNotRegress(t *testing.T) {
	structural, exempt := 0, 0
	for _, s := range Bundled {
		for _, req := range Requirements {
			switch s.Evidence[req].Kind {
			case Structural:
				structural++
			case Exemption:
				exempt++
			}
		}
	}
	if structural < structuralEvidenceFloor {
		t.Errorf("%d cells carry source-checked (Structural) evidence, was %d. A requirement that used to be "+
			"checked against the tree is now taken on a named test or an exemption; restore the structural check, "+
			"or lower the floor deliberately and say why.", structural, structuralEvidenceFloor)
	}
	if exempt > exemptionCeiling {
		t.Errorf("%d requirements are exempted, ceiling is %d. An exemption is what this contract does NOT "+
			"guarantee; adding one is a decision to make in review, not a way to turn a failing cell green.",
			exempt, exemptionCeiling)
	}
}

func findSidecar(id, role string) Sidecar {
	for _, s := range Bundled {
		if s.ID == id && s.Role == role {
			return s
		}
	}
	return Sidecar{}
}
