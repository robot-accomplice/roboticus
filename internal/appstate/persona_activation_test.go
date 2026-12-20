package appstate

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestManifestKind_DefaultsToAppAndValidates(t *testing.T) {
	mDefault, err := ReadManifest(writeManifest(t, `
[package]
name = "helper-tool"
version = "1.0.0"
`))
	if err != nil {
		t.Fatalf("read default manifest: %v", err)
	}
	if mDefault.EffectiveKind() != AppKindApp || mDefault.Package.Kind != AppKindApp {
		t.Fatalf("default kind = %q, want %q", mDefault.EffectiveKind(), AppKindApp)
	}

	mPersona, err := ReadManifest(writeManifest(t, `
[package]
name = "project-manager"
kind = "persona"
version = "1.0.0"
`))
	if err != nil {
		t.Fatalf("read persona manifest: %v", err)
	}
	if mPersona.EffectiveKind() != AppKindPersona {
		t.Fatalf("persona kind = %q, want %q", mPersona.EffectiveKind(), AppKindPersona)
	}

	if _, err := ReadManifest(writeManifest(t, `
[package]
name = "bad-kind"
kind = "daemon"
`)); err == nil {
		t.Fatal("expected error for unknown package.kind")
	}
}

func TestPersonaActivation_SingleActivePersonaAndAuditTrail(t *testing.T) {
	root := filepath.Join(t.TempDir(), "profiles")

	if err := registerInstall(root, &Manifest{
		Package: Package{Name: "project-manager", Kind: AppKindPersona, Version: "1.0.0"},
		Profile: Profile{AgentName: "PM"},
	}, filepath.Join(root, "project-manager")); err != nil {
		t.Fatalf("register pm: %v", err)
	}
	if err := registerInstall(root, &Manifest{
		Package: Package{Name: "executive-assistant", Kind: AppKindPersona, Version: "1.0.0"},
		Profile: Profile{AgentName: "EA"},
	}, filepath.Join(root, "executive-assistant")); err != nil {
		t.Fatalf("register ea: %v", err)
	}
	if err := registerInstall(root, &Manifest{
		Package: Package{Name: "notes-sync", Kind: AppKindApp, Version: "1.0.0"},
	}, filepath.Join(root, "notes-sync")); err != nil {
		t.Fatalf("register notes-sync: %v", err)
	}

	// Non-persona app cannot run without an active persona.
	if _, err := ResolveNonPersonaHostPersona(root, "notes-sync"); err == nil {
		t.Fatal("expected non-persona app to fail when no persona is active")
	}

	// Activate first persona.
	ev1, err := ActivatePersona(root, "project-manager", "alice")
	if err != nil {
		t.Fatalf("activate pm: %v", err)
	}
	if ev1.Action != "activate" || ev1.Persona != "project-manager" || ev1.Actor != "alice" {
		t.Fatalf("unexpected activate event: %+v", ev1)
	}

	// Activating a second persona fails, names the active one, and leaves the first active.
	_, err = ActivatePersona(root, "executive-assistant", "alice")
	if err == nil || !strings.Contains(err.Error(), "project-manager") {
		t.Fatalf("expected error naming active persona project-manager, got: %v", err)
	}
	active, err := ActivePersona(root)
	if err != nil || active == nil || active.Name != "project-manager" {
		t.Fatalf("active persona after failed switch = %+v (err=%v), want project-manager", active, err)
	}

	// Non-persona app resolves to the active persona's policy/budget context.
	host, err := ResolveNonPersonaHostPersona(root, "notes-sync")
	if err != nil {
		t.Fatalf("resolve host persona: %v", err)
	}
	if host.Name != "project-manager" {
		t.Fatalf("host persona = %q, want project-manager", host.Name)
	}

	// Deactivate first persona, then activate second persona.
	ev2, err := DeactivatePersona(root, "project-manager", "alice")
	if err != nil {
		t.Fatalf("deactivate pm: %v", err)
	}
	if ev2.Action != "deactivate" || ev2.PreviousPersona != "project-manager" {
		t.Fatalf("unexpected deactivate event: %+v", ev2)
	}

	if _, err := ActivatePersona(root, "executive-assistant", "bob"); err != nil {
		t.Fatalf("activate ea after deactivation: %v", err)
	}

	// Audit trail recorded all three transitions.
	audit, err := ReadPersonaAudit(root)
	if err != nil {
		t.Fatalf("read audit: %v", err)
	}
	if len(audit) != 3 {
		t.Fatalf("audit count = %d, want 3: %+v", len(audit), audit)
	}
	if audit[0].Action != "activate" || audit[1].Action != "deactivate" || audit[2].Persona != "executive-assistant" {
		t.Fatalf("unexpected audit trail: %+v", audit)
	}
}
