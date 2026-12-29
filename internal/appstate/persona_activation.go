package appstate

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// PersonaAuditEvent records a persona activation or deactivation in the audit trail.
type PersonaAuditEvent struct {
	Timestamp       string `json:"timestamp"`
	Actor           string `json:"actor"`
	Action          string `json:"action"` // "activate" or "deactivate"
	Persona         string `json:"persona"`
	PreviousPersona string `json:"previous_persona,omitempty"`
}

func personaAuditPath(profilesRoot string) string {
	return filepath.Join(filepath.Dir(profilesRoot), "persona_audit.jsonl")
}

func appendPersonaAudit(profilesRoot string, ev PersonaAuditEvent) error {
	p := personaAuditPath(profilesRoot)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = f.Write(append(line, '\n'))
	return err
}

// ReadPersonaAudit returns recorded persona activation/deactivation audit events.
func ReadPersonaAudit(profilesRoot string) ([]PersonaAuditEvent, error) {
	f, err := os.Open(personaAuditPath(profilesRoot))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	var out []PersonaAuditEvent
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var ev PersonaAuditEvent
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			return nil, fmt.Errorf("parse persona audit record: %w", err)
		}
		out = append(out, ev)
	}
	return out, sc.Err()
}

// ActivePersona returns the single currently active persona, or nil if none is active.
func ActivePersona(profilesRoot string) (*InstalledApp, error) {
	apps, err := ReadRegistry(profilesRoot)
	if err != nil {
		return nil, err
	}
	for i := range apps {
		if apps[i].Active && apps[i].EffectiveKind() == AppKindPersona {
			cp := apps[i]
			return &cp, nil
		}
	}
	return nil, nil
}

// ActivatePersona activates an installed persona. At most one persona may be active
// per agent: activating a second persona fails with an error naming the active one
// and leaves the first persona active.
func ActivatePersona(profilesRoot, name, actor string) (*PersonaAuditEvent, error) {
	apps, err := ReadRegistry(profilesRoot)
	if err != nil {
		return nil, err
	}
	targetIdx := -1
	var activeOther string
	for i := range apps {
		if apps[i].Name == name {
			targetIdx = i
		}
		if apps[i].Active && apps[i].EffectiveKind() == AppKindPersona && apps[i].Name != name {
			activeOther = apps[i].Name
		}
	}
	if targetIdx < 0 {
		return nil, fmt.Errorf("app %q is not installed", name)
	}
	if apps[targetIdx].EffectiveKind() != AppKindPersona {
		return nil, fmt.Errorf("app %q has kind %q and cannot be activated as a persona; non-persona apps run under the active persona",
			name, apps[targetIdx].EffectiveKind())
	}
	if activeOther != "" {
		return nil, fmt.Errorf("cannot activate persona %q: persona %q is already active; deactivate %q first",
			name, activeOther, activeOther)
	}
	prev := ""
	if apps[targetIdx].Active {
		prev = name
	}
	apps[targetIdx].Active = true
	if err := writeRegistry(profilesRoot, apps); err != nil {
		return nil, err
	}
	if strings.TrimSpace(actor) == "" {
		actor = "operator"
	}
	ev := PersonaAuditEvent{
		Timestamp:       time.Now().UTC().Format(time.RFC3339),
		Actor:           actor,
		Action:          "activate",
		Persona:         name,
		PreviousPersona: prev,
	}
	if err := appendPersonaAudit(profilesRoot, ev); err != nil {
		return nil, err
	}
	return &ev, nil
}

// DeactivatePersona deactivates an active persona and records the audit event.
func DeactivatePersona(profilesRoot, name, actor string) (*PersonaAuditEvent, error) {
	apps, err := ReadRegistry(profilesRoot)
	if err != nil {
		return nil, err
	}
	targetIdx := -1
	for i := range apps {
		if apps[i].Name == name {
			targetIdx = i
			break
		}
	}
	if targetIdx < 0 {
		return nil, fmt.Errorf("app %q is not installed", name)
	}
	if apps[targetIdx].EffectiveKind() != AppKindPersona {
		return nil, fmt.Errorf("app %q has kind %q and is not a persona", name, apps[targetIdx].EffectiveKind())
	}
	if !apps[targetIdx].Active {
		return nil, fmt.Errorf("persona %q is not currently active", name)
	}
	apps[targetIdx].Active = false
	if err := writeRegistry(profilesRoot, apps); err != nil {
		return nil, err
	}
	if strings.TrimSpace(actor) == "" {
		actor = "operator"
	}
	ev := PersonaAuditEvent{
		Timestamp:       time.Now().UTC().Format(time.RFC3339),
		Actor:           actor,
		Action:          "deactivate",
		Persona:         name,
		PreviousPersona: name,
	}
	if err := appendPersonaAudit(profilesRoot, ev); err != nil {
		return nil, err
	}
	return &ev, nil
}

// ResolveNonPersonaHostPersona returns the active persona whose approval policy,
// budgets, channels, and memory scope govern a non-persona app's execution.
// Enforces Rule 2: a non-persona app never runs on its own.
func ResolveNonPersonaHostPersona(profilesRoot, appName string) (*InstalledApp, error) {
	apps, err := ReadRegistry(profilesRoot)
	if err != nil {
		return nil, err
	}
	var target *InstalledApp
	var active *InstalledApp
	for i := range apps {
		if apps[i].Name == appName {
			cp := apps[i]
			target = &cp
		}
		if apps[i].Active && apps[i].EffectiveKind() == AppKindPersona {
			cp := apps[i]
			active = &cp
		}
	}
	if target == nil {
		return nil, fmt.Errorf("app %q is not installed", appName)
	}
	if target.EffectiveKind() == AppKindPersona {
		return target, nil
	}
	if active == nil {
		return nil, fmt.Errorf("non-persona app %q cannot run without an active persona; activate a persona first", appName)
	}
	return active, nil
}
