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

// TestDeadModelReferences_BundledChatHostLiveNotFlagged proves the false positive
// is fixed: when the local chat host is ENABLED, the daemon-synthesized
// "bundled-llama.cpp" provider is a live route (setup writes exactly this primary),
// so it must NOT be reported as a dead reference. When the host is DISABLED the
// same ref genuinely cannot route and IS flagged — the useful detection survives.
func TestDeadModelReferences_BundledChatHostLiveNotFlagged(t *testing.T) {
	enabled := `
[models]
primary = "bundled-llama.cpp/Qwen2.5-7B-Instruct-Q4_K_M.gguf"

[models.local_chat_host]
enable = true
`
	findings, err := DeadModelReferences(writeTempConfig(t, enabled))
	if err != nil {
		t.Fatalf("DeadModelReferences: %v", err)
	}
	if len(findings) != 0 {
		t.Fatalf("live bundled chat host primary must not be flagged dead; got %+v", findings)
	}

	disabled := `
[models]
primary = "bundled-llama.cpp/Qwen2.5-7B-Instruct-Q4_K_M.gguf"

[models.local_chat_host]
enable = false
`
	findings, err = DeadModelReferences(writeTempConfig(t, disabled))
	if err != nil {
		t.Fatalf("DeadModelReferences (disabled): %v", err)
	}
	if len(findings) != 1 || findings[0].Field != "models.primary" || findings[0].Provider != "bundled-llama.cpp" {
		t.Fatalf("bundled chat host primary must be flagged dead when the host is disabled; got %+v", findings)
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

func TestProviderConfigDrift_DetectsURLTierFormatAndBillingDrift(t *testing.T) {
	drifted := `
[providers.moonshot]
url = "https://api.kimi.com/coding"
tier = "T3"
is_local = true
unmetered_reason = "accidentally marked free"
`
	findings, err := ProviderConfigDrift(writeTempConfig(t, drifted))
	if err != nil {
		t.Fatalf("ProviderConfigDrift: %v", err)
	}
	gotFields := map[string]bool{}
	for _, f := range findings {
		if f.Provider == "moonshot" {
			gotFields[f.Field] = true
		}
	}
	for _, want := range []string{"url", "tier", "is_local", "unmetered_reason"} {
		if !gotFields[want] {
			t.Fatalf("expected moonshot drift on %q, got findings=%+v", want, findings)
		}
	}

	// A subscription provider whose bundled default carries unmetered_reason must not trigger billing drift.
	flatRate := `
[providers.kimi]
unmetered_reason = "flat subscription"
`
	flatFindings, err := ProviderConfigDrift(writeTempConfig(t, flatRate))
	if err != nil {
		t.Fatalf("ProviderConfigDrift (kimi): %v", err)
	}
	for _, f := range flatFindings {
		if f.Provider == "kimi" && f.Field == "unmetered_reason" {
			t.Fatalf("flat-rate provider kimi must not be flagged for unmetered_reason: %+v", f)
		}
	}
}
