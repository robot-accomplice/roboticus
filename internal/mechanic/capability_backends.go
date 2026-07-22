// capability_backends.go — the LOCAL-BACKEND half of the capability domain, split from
// capability_domain.go (~500-line file cap).
//
// The checks here answer the same question as the rest of the domain (can this configured
// capability work right now?) for two capabilities whose failure is provable WITHOUT touching the
// network: a local speech backend whose executable is not on the box, and a mailbox whose
// credential is not in the keystore. Both fail today only at the moment of use -- the operator
// speaks and nothing transcribes, or an email is composed and the send fails -- which is exactly
// the invisible-until-it-costs-something shape this domain exists to end.
//
// Standard 3 (skip, do not guess) is what bounds them: reachability of a CLOUD speech backend or a
// mail server is a network question, so neither is asked here. Whether a file exists and whether a
// secret is present are queries, and only those are answered.

package mechanic

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/mailruntime"
	"roboticus/internal/voice"
)

// checkLocalSpeechBackends reports a configured LOCAL speech backend that cannot run on this box.
// Today that surfaces only when someone speaks to the agent and nothing happens.
//
// The verdict comes from voice.LocalBackendProblems, which uses the runtime's OWN resolvers. This
// check first re-implemented the lookup and was wrong twice in one sitting -- it searched PATH for
// `whisper-cli` only where the runtime also accepts `whisper`, and it knew nothing of piper's
// packaged runtime directory -- so it would have reported a working box as broken. A second copy of
// "where does the binary live" is the defect, not the fix.
func (d capabilityDomain) checkLocalSpeechBackends(report *DomainReport, a *CapabilityAnalysis) {
	if d.cfg == nil || !d.cfg.Voice.Enabled {
		return
	}
	problems := voice.LocalBackendProblems(voice.ConfigFromCore(*d.cfg))
	// Checked counts the backends we were ABLE to judge: a cloud backend is not one of them, so
	// the report distinguishes "local backends are fine" from "there were none to check".
	a.SpeechBackendsChecked = localSpeechBackendCount(d.cfg)
	for _, p := range problems {
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("voice is enabled with the local %s backend %q, which cannot start: %s",
				p.Role, p.Backend, p.Detail),
			Remediation: fmt.Sprintf("install the backend and point %s at it, or switch the %s backend to a cloud one. "+
				"Until then the capability is configured but cannot run, and fails only at the moment someone uses it.",
				p.ConfigKey, p.Role),
		})
	}
}

// localSpeechBackendCount reports how many of the two speech roles are configured to a LOCAL
// backend, which is how many this domain can answer for at all.
func localSpeechBackendCount(cfg *core.Config) int {
	n := 0
	for _, backend := range []string{cfg.Voice.STTBackend, cfg.Voice.TTSBackend} {
		switch voice.NormalizeBackend(backend) {
		case voice.BackendWhisperCPP, voice.BackendPiper, voice.BackendMacOSSay:
			n++
		}
	}
	return n
}

// checkMailCredentials reports a configured mailbox whose credential is absent from the keystore.
//
// Standard 3 governs the shape: with no unlocked keystore the check does not run at all rather
// than reporting every mailbox as broken, and MailboxesChecked stays 0 so the report distinguishes
// "no problem found" from "never looked".
func (d capabilityDomain) checkMailCredentials(report *DomainReport, a *CapabilityAnalysis) {
	email := d.cfg.Channels.Email
	if email == nil || !email.Enabled {
		return
	}
	if d.keystore == nil || !d.keystore.IsUnlocked() {
		return
	}
	a.MailboxesChecked = 1

	secret, key := mailruntime.SecretEmailPassword, "the mailbox password"
	if email.UseOAuth2 {
		secret, key = mailruntime.SecretEmailOAuth2Token, "the mailbox OAuth2 token"
	}
	if d.secretPresent(secret) {
		return
	}
	report.Proposed = append(report.Proposed, Action{
		Summary: fmt.Sprintf("the email channel is enabled but %s is not in the keystore (%q): the mailbox cannot authenticate", key, secret),
		Remediation: fmt.Sprintf("store it with `roboticus keys set %s`. Until then the channel is registered and looks active, "+
			"and every send or poll fails at the moment it is attempted.", secret),
	})
}

// secretPresent reports whether a secret is in the keystore under its canonical name or any alias
// the config layer would also accept, so this check agrees with what mailruntime actually resolves.
func (d capabilityDomain) secretPresent(name string) bool {
	if strings.TrimSpace(d.keystore.GetOrEmpty(name)) != "" {
		return true
	}
	for _, alias := range core.ProviderKeystoreNames(name) {
		if strings.TrimSpace(d.keystore.GetOrEmpty(alias)) != "" {
			return true
		}
	}
	return false
}
