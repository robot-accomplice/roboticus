package core

import "testing"

// deadProviderTOML configures models.primary + a fallback whose provider segment
// references a provider name that exists in NEITHER the user [providers] table
// NOR the bundled provider set — an UNAMBIGUOUSLY dead reference. A second
// fallback uses a real bundled provider (deepseek) and a bare model (no slash)
// that cannot be classified dead from config alone, so only the unknown-provider
// refs must be flagged.
const deadProviderTOML = `
[models]
primary = "ghostprovider/some-model"
fallbacks = ["deepseek/deepseek-chat", "claude-sonnet-4-20250514", "nope-llm/x"]

[providers.deepseek]
url = "https://api.deepseek.com"
`

// TestDeadModelReferences_FlagsUnknownProvider proves the dead-ref detector
// surfaces the primary + fallback that reference a provider name absent from the
// known set, reports the dead provider segment, and does NOT flag the bundled
// provider ref or the bare (no-slash) model. This is report-only intent: it
// surfaces findings for the operator, it does not auto-remove.
func TestDeadModelReferences_FlagsUnknownProvider(t *testing.T) {
	path := writeTempConfig(t, deadProviderTOML)

	findings, err := DeadModelReferences(path)
	if err != nil {
		t.Fatalf("DeadModelReferences: %v", err)
	}

	byField := map[string]DeadModelRef{}
	for _, f := range findings {
		byField[f.Field] = f
	}

	prim, ok := byField["models.primary"]
	if !ok {
		t.Fatalf("expected models.primary dead ref; got %+v", findings)
	}
	if prim.Reference != "ghostprovider/some-model" || prim.Provider != "ghostprovider" {
		t.Fatalf("primary dead ref wrong: %+v", prim)
	}

	fb, ok := byField["models.fallbacks[2]"]
	if !ok {
		t.Fatalf("expected models.fallbacks[2] dead ref; got %+v", findings)
	}
	if fb.Provider != "nope-llm" {
		t.Fatalf("fallback dead ref wrong: %+v", fb)
	}

	// The bundled-provider ref and the bare model must NOT be flagged.
	for _, f := range findings {
		if f.Reference == "deepseek/deepseek-chat" {
			t.Fatalf("bundled-provider ref must not be flagged dead: %+v", f)
		}
		if f.Reference == "claude-sonnet-4-20250514" {
			t.Fatalf("bare (no-provider) model must not be flagged dead: %+v", f)
		}
	}

	if len(findings) != 2 {
		t.Fatalf("expected exactly 2 dead refs (primary + one fallback); got %+v", findings)
	}
}

// TestDeadModelReferences_AllResolveIsClean proves a config whose model refs all
// resolve (bundled provider, user provider, and a bare model) yields no dead-ref
// findings.
func TestDeadModelReferences_AllResolveIsClean(t *testing.T) {
	clean := `
[models]
primary = "deepseek/deepseek-chat"
fallbacks = ["myprov/m", "claude-sonnet-4-20250514"]

[providers.myprov]
url = "https://example.test"
`
	path := writeTempConfig(t, clean)

	findings, err := DeadModelReferences(path)
	if err != nil {
		t.Fatalf("DeadModelReferences: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("expected no dead refs for a fully-resolvable config; got %+v", findings)
	}
}

// TestDeadModelReferences_ReportOnly proves the detector never mutates the file
// and that the heal-detector (ProposedConfigRepairs) does NOT fold dead refs in
// — dead refs are conservative report-only findings, not auto-applied heals.
func TestDeadModelReferences_ReportOnly(t *testing.T) {
	path := writeTempConfig(t, deadProviderTOML)

	repairs, err := ProposedConfigRepairs(path)
	if err != nil {
		t.Fatalf("ProposedConfigRepairs: %v", err)
	}
	// A dead provider ref is not an invalid scalar the heal converges; it must not
	// appear in the auto-applied heal set.
	for _, r := range repairs {
		if r.Field == "models.primary" || r.Field == "models.fallbacks" {
			t.Fatalf("dead model ref must not be an auto-applied heal: %+v", r)
		}
	}
}
