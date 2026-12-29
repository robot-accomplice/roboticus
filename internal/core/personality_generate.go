package core

import (
	"fmt"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// GenerateOperatorTOML builds a valid OPERATOR.toml from wizard inputs (KOP-389).
// Only populated fields are emitted so CheckPersonalityFiles passes with zero warnings.
func GenerateOperatorTOML(name, role, timezone, emailAddress, emailLabel, contextNotes string) string {
	cfg := OperatorConfig{
		Identity: OperatorIdentity{
			Name:     strings.TrimSpace(name),
			Role:     strings.TrimSpace(role),
			Timezone: strings.TrimSpace(timezone),
		},
		Context: strings.TrimSpace(contextNotes),
	}
	if addr := strings.TrimSpace(emailAddress); addr != "" {
		lbl := strings.TrimSpace(emailLabel)
		if lbl == "" {
			lbl = "primary"
		}
		cfg.Identity.Emails = []OperatorEmail{{Address: addr, Label: lbl}}
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Sprintf("[identity]\nname = %q\n", cfg.Identity.Name)
	}
	return string(data)
}

// GenerateDirectivesTOML builds a valid DIRECTIVES.toml from wizard inputs (KOP-389).
// Priorities may be semicolon- or comma-separated.
func GenerateDirectivesTOML(prioritiesRaw, workflow, contextNotes string) string {
	var priorities []string
	for _, part := range strings.FieldsFunc(prioritiesRaw, func(r rune) bool { return r == ';' || r == ',' }) {
		if s := strings.TrimSpace(part); s != "" {
			priorities = append(priorities, s)
		}
	}
	cfg := DirectivesConfig{
		Priorities: priorities,
		Integrations: DirectivesIntegrations{
			Workflow: strings.TrimSpace(workflow),
		},
		Context: strings.TrimSpace(contextNotes),
	}
	data, err := toml.Marshal(cfg)
	if err != nil {
		return fmt.Sprintf("context = %q\n", cfg.Context)
	}
	return string(data)
}
