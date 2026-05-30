package pipeline

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
)

const (
	accessStateNotConfigured    = "not_configured"
	accessStateConfiguredNoAuth = "configured_auth_unverified"
)

// Scaffolding phrase constants shared by the producer (SummaryFor, below) and
// the output-leak guard (SystemPromptLeakGuard). The snapshot is model-facing
// grounding — it must reach the model but never the user — so these phrases are
// also leak signatures. Defining them once keeps producer and guard from
// drifting. configuredAccessAuthoritativeStateMarker is intentionally the bare
// substring so it also matches the capability snapshot's "...authoritative
// runtime state for capability questions" phrasing.
const (
	configuredAccessAuthoritativeStateMarker = "authoritative runtime state"
	configuredAccessSnapshotHeader           = "Configured access snapshot (" + configuredAccessAuthoritativeStateMarker + "):"
	configuredAccessNoInferDirective         = "Do not infer access from installed skills, selected tools, memory, filesystem paths, or generic integration wording."
)

// ConfiguredAccessSnapshot is the runtime-owned access truth injected into the
// model prompt as grounding for integration-access turns, and used by agency
// policy, UI/API surfaces, and future soaks.
type ConfiguredAccessSnapshot struct {
	Surfaces []ConfiguredAccessSurface
}

type ConfiguredAccessSurface struct {
	Name                string
	Configured          bool
	Enabled             bool
	ReadPermission      string
	WritePermission     string
	ChannelReachability string
	CredentialProof     string
	Evidence            []string
}

// ConfiguredAccessFromConfig derives integration access facts from runtime
// config without consulting connector-local behavior or model memory.
func ConfiguredAccessFromConfig(cfg *core.Config) ConfiguredAccessSnapshot {
	if cfg == nil {
		return ConfiguredAccessSnapshot{
			Surfaces: []ConfiguredAccessSurface{
				configuredCalendarAccess(),
				configuredEmailAccess(nil),
			},
		}
	}
	return ConfiguredAccessSnapshot{
		Surfaces: []ConfiguredAccessSurface{
			configuredCalendarAccess(),
			configuredEmailAccess(cfg.Channels.Email),
		},
	}
}

func configuredCalendarAccess() ConfiguredAccessSurface {
	return ConfiguredAccessSurface{
		Name:                "calendar",
		Configured:          false,
		Enabled:             false,
		ReadPermission:      accessStateNotConfigured,
		WritePermission:     accessStateNotConfigured,
		ChannelReachability: accessStateNotConfigured,
		CredentialProof:     accessStateNotConfigured,
		Evidence:            []string{"no calendar runtime config section is present"},
	}
}

func configuredEmailAccess(email *core.EmailConfig) ConfiguredAccessSurface {
	if email == nil {
		return ConfiguredAccessSurface{
			Name:                "email",
			Configured:          false,
			Enabled:             false,
			ReadPermission:      accessStateNotConfigured,
			WritePermission:     accessStateNotConfigured,
			ChannelReachability: accessStateNotConfigured,
			CredentialProof:     accessStateNotConfigured,
			Evidence:            []string{"channels.email is not configured"},
		}
	}

	readConfigured := strings.TrimSpace(email.IMAPHost) != "" || strings.TrimSpace(email.POP3Host) != ""
	writeConfigured := strings.TrimSpace(email.SMTPHost) != ""
	evidence := []string{"channels.email is configured"}
	if email.Enabled {
		evidence = append(evidence, "channels.email.enabled=true")
	} else {
		evidence = append(evidence, "channels.email.enabled=false")
	}
	evidence = appendMailEndpointEvidence(evidence, "imap", email.IMAPHost, email.IMAPPort)
	evidence = appendMailEndpointEvidence(evidence, "pop3", email.POP3Host, email.POP3Port)
	evidence = appendMailEndpointEvidence(evidence, "smtp", email.SMTPHost, email.SMTPPort)
	if strings.TrimSpace(email.Username) != "" {
		evidence = append(evidence, "username is configured")
	} else {
		evidence = append(evidence, "username is missing")
	}
	if looksLikeLocalMailEndpoint(email.IMAPHost) || looksLikeLocalMailEndpoint(email.SMTPHost) || looksLikeLocalMailEndpoint(email.POP3Host) {
		evidence = append(evidence, "local mail endpoint detected")
	}

	return ConfiguredAccessSurface{
		Name:                "email",
		Configured:          readConfigured || writeConfigured || strings.TrimSpace(email.Username) != "",
		Enabled:             email.Enabled,
		ReadPermission:      accessPermissionState(readConfigured),
		WritePermission:     accessPermissionState(writeConfigured),
		ChannelReachability: channelReachability(email.Enabled, readConfigured || writeConfigured),
		CredentialProof:     credentialProofState(email),
		Evidence:            evidence,
	}
}

func appendMailEndpointEvidence(evidence []string, label, host string, port int) []string {
	host = strings.TrimSpace(host)
	if host == "" {
		return append(evidence, label+" endpoint is missing")
	}
	if port > 0 {
		return append(evidence, fmt.Sprintf("%s endpoint configured at %s:%d", label, host, port))
	}
	return append(evidence, fmt.Sprintf("%s endpoint configured at %s", label, host))
}

func accessPermissionState(configured bool) string {
	if !configured {
		return accessStateNotConfigured
	}
	return accessStateConfiguredNoAuth
}

func channelReachability(enabled bool, configured bool) string {
	if !configured {
		return accessStateNotConfigured
	}
	if !enabled {
		return "configured_disabled"
	}
	return "enabled_auth_unverified"
}

func credentialProofState(email *core.EmailConfig) string {
	if email == nil {
		return accessStateNotConfigured
	}
	if strings.TrimSpace(email.Username) == "" {
		return accessStateNotConfigured
	}
	if email.UseOAuth2 && strings.TrimSpace(email.OAuth2TokenEnv) != "" {
		return "credential_reference_configured_auth_unverified"
	}
	return "username_configured_secret_unverified"
}

func looksLikeLocalMailEndpoint(host string) bool {
	host = strings.TrimSpace(strings.ToLower(host))
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

func (s ConfiguredAccessSnapshot) SummaryFor(query string) string {
	if !IsConfiguredAccessQuery(query) {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(configuredAccessSnapshotHeader + "\n")
	for _, surface := range s.Surfaces {
		_, _ = fmt.Fprintf(&sb, "- %s: configured=%t, enabled=%t, read=%s, write=%s, reachability=%s, credential_proof=%s\n",
			surface.Name,
			surface.Configured,
			surface.Enabled,
			surface.ReadPermission,
			surface.WritePermission,
			surface.ChannelReachability,
			surface.CredentialProof,
		)
		if len(surface.Evidence) > 0 {
			_, _ = fmt.Fprintf(&sb, "  evidence: %s\n", strings.Join(surface.Evidence, "; "))
		}
	}
	sb.WriteString(configuredAccessNoInferDirective)
	return strings.TrimSpace(sb.String())
}

func IsConfiguredAccessQuery(content string) bool {
	lower := strings.ToLower(strings.Join(strings.Fields(content), " "))
	if lower == "" {
		return false
	}
	if !shortcutContainsAny(lower, []string{"access", "configured", "connected", "permission", "permissions", "read", "send"}) {
		return false
	}
	return shortcutContainsAny(lower, []string{"calendar", "email", "mail", "imap", "pop3", "smtp", "proton"})
}
