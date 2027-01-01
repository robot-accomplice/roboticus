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
// secret is present are queries, and those are answered.
//
// The bundled whisper sidecar is the one case where a LOOPBACK request is also made, and it does
// not weaken the rule: the endpoint is this instance's own daemon on 127.0.0.1, not a third party,
// so "is it serving the artifact I pinned?" is a local fact with a bounded answer rather than a
// guess about somebody else's uptime. voice.LocalBackendProblems owns that probe; this file does
// not make it, exactly as it does not resolve binary paths itself.

package mechanic

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"roboticus/internal/browser"
	"roboticus/internal/browserruntime"
	"roboticus/internal/core"
	"roboticus/internal/mailruntime"
	"roboticus/internal/proc"
	"roboticus/internal/proc/procinspect"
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
func (d capabilityDomain) checkLocalSpeechBackends(ctx context.Context, report *DomainReport, a *CapabilityAnalysis) {
	if d.cfg == nil || !d.cfg.Voice.Enabled {
		return
	}
	problems := voice.LocalBackendProblems(ctx, voice.ConfigFromCore(*d.cfg))
	// Checked counts the backends we were ABLE to judge: a cloud backend is not one of them, so
	// the report distinguishes "local backends are fine" from "there were none to check".
	a.SpeechBackendsChecked = localSpeechBackendCount(d.cfg)
	for _, p := range problems {
		// LocalBackendProblems no longer returns macos_speech (its readiness is owned solely by
		// checkMacOSSpeechAuthorization, which carries the grant-first remediation), so there is
		// nothing to skip here. Any macos_speech problem reaching this loop would be a regression.
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("voice is enabled with the local %s backend %q, which cannot start: %s",
				p.Role, p.Backend, p.Detail),
			Remediation: speechBackendRemediation(p),
		})
	}
	// A cloud backend's reachability is not asked here, but whether its key is in the keystore is
	// a local fact. A keyless OpenAI backend failed every voice note with 401 and nothing warned.
	for _, p := range voice.CloudKeyProblems(voice.ConfigFromCore(*d.cfg)) {
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("voice is enabled with the cloud backend %q for %s, which cannot authenticate: %s",
				p.Backend, p.Role, p.Detail),
			Remediation: fmt.Sprintf("store the key with `roboticus keystore set openai_api_key`, or set %s to a local backend.", p.ConfigKey),
		})
	}
}

// speechBackendRemediation is the fix instruction for one unrunnable speech backend.
//
// The bundled whisper sidecar gets its own, because the generic one is wrong for it:
// the daemon provisions and supervises that binary and model, so telling the operator
// to "install the backend and point voice.whisper_sidecar_enable at it" sends them
// looking for an install that does not exist. The reason it cannot run - including
// that nothing takes over from it - is already in the Summary, carried from
// voice.BackendProblem.Detail, so it is not restated here.
func speechBackendRemediation(p voice.BackendProblem) string {
	if p.Backend == voice.BackendBundledWhisper {
		return fmt.Sprintf("this sidecar is provisioned and supervised by the roboticus daemon, not installed by hand: "+
			"start the daemon and let it finish provisioning and bind its endpoint, or set %s = false and configure a "+
			"speech-to-text backend this box can run.", p.ConfigKey)
	}
	return fmt.Sprintf("install the backend and point %s at it, or switch the %s backend to a cloud one. "+
		"Until then the capability is configured but cannot run, and fails only at the moment someone uses it.",
		p.ConfigKey, p.Role)
}

// localSpeechBackendCount reports how many of the two speech roles are configured to a LOCAL
// backend, which is how many this domain can answer for at all.
//
// The bundled whisper sidecar OWNS speech-to-text when it is enabled, whatever stt_backend
// says (voice.configureTranscriber selects it unconditionally). Reading stt_backend verbatim
// would report "no local backends to check" on a box whose transcription is entirely local,
// which is the same lie in the other direction as reporting a working box broken.
func localSpeechBackendCount(cfg *core.Config) int {
	n := 0
	backends := []string{cfg.Voice.STTBackend, cfg.Voice.TTSBackend}
	if cfg.Voice.WhisperSidecarEnable {
		backends[0] = voice.BackendBundledWhisper
	}
	for _, backend := range backends {
		switch voice.NormalizeBackend(backend) {
		case voice.BackendWhisperCPP, voice.BackendBundledWhisper, voice.BackendPiper, voice.BackendMacOSSay:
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

// checkStrandedBrowsers reports a Chrome this framework launched that outlived the daemon which
// launched it and can no longer be adopted by anything.
//
// This is a QUERY, not a probe. The PID is recorded into the profile's own launch marker at the
// moment of spawn, so finding the leftover is reading a file and asking the OS whether that
// process is alive -- no port scanning, and nothing that could name a process we did not start.
// That distinction is the whole design: cleanup by port means killing whatever holds a port, and
// this codebase does not do that.
//
// A running Chrome is NOT automatically a finding. Connect-or-launch deliberately adopts a
// still-running browser on restart, because that is what preserves the agent's logged-in sessions.
// The finding is a browser nothing will ever adopt:
//
//   - the browser is switched off in config, so no future start will look for it; or
//   - its profile is not the one this instance now uses, so a start would launch a second Chrome
//     and leave this one running forever.
//
// Propose-only, and deliberately so: the operator may have that window open in front of them.
func (d capabilityDomain) checkStrandedBrowsers(report *DomainReport, a *CapabilityAnalysis, liveProfile string, profileRoots []string) {
	for _, dir := range managedProfileDirs(profileRoots) {
		rec, ok := browser.ReadOwnerRecord(dir)
		if !ok || rec.PID <= 0 {
			continue // legacy marker or none: no PID recorded, so there is nothing to check
		}
		a.BrowserPIDsChecked++
		if !proc.IsAlive(rec.PID) {
			continue
		}
		// CORROBORATE before naming a PID in a remediation the operator may act on. A live PID is
		// not proof the process is ours: PIDs are reused, and this domain's remediation names an
		// exact process to STOP. A process whose command line does not name this profile directory
		// is a stranger wearing a recycled number, and proposing its termination would be the
		// blind-kill this codebase refuses with one extra step in front of it. ExecPath and
		// ProfileDir were recorded at spawn for this check and nothing had ever read them.
		if cmd, readable := procinspect.CommandLine(rec.PID); !readable || !browser.CommandLineNamesProfile(cmd, dir) {
			continue
		}
		adoptable := d.cfg.Browser.Enabled && cleanAbs(dir) == cleanAbs(liveProfile)
		if adoptable {
			// A live browser on the live profile is the adoption path working as designed.
			continue
		}
		reason := "its profile is no longer the one this instance uses, so a start would launch a second browser and leave this one running"
		if !d.cfg.Browser.Enabled {
			reason = "the browser is disabled in config, so nothing will ever adopt it"
		}
		a.StrandedBrowserPIDs = append(a.StrandedBrowserPIDs, rec.PID)
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("a browser this framework launched (pid %d, port %d, profile %q) is still running and %s",
				rec.PID, rec.Port, dir, reason),
			Remediation: fmt.Sprintf("stop that process (pid %d) once you are sure nothing is using the window. "+
				"It holds the profile open and its debugging port; the pid comes from the launch record in the "+
				"profile, not from scanning ports, so it names only a browser this framework started.", rec.PID),
		})
	}
}

// managedProfileDirs lists the managed profile directories present under the given roots.
// Deduplicated because roots overlap in real configs (a workspace nested under the instance dir).
func managedProfileDirs(roots []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, root := range roots {
		if strings.TrimSpace(root) == "" {
			continue
		}
		dir := filepath.Join(root, browserruntime.ManagedProfileDirName)
		abs := cleanAbs(dir)
		if seen[abs] {
			continue
		}
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		seen[abs] = true
		out = append(out, dir)
	}
	return out
}

// managedProfileRoots lists the shallow trees a managed browser profile can live in. A managed
// profile is always a DIRECT child of one of these, so no deep search is ever needed.
//
// One list, shared by the disk domain (which reclaims an abandoned profile) and the capability
// domain (which reports the browser still holding one). They must look in the same places: a
// profile one searched and the other did not is either an unreclaimed orphan or, worse, a reclaim
// with no liveness interlock behind it.
func managedProfileRoots(cfg *core.Config, configPath string) []string {
	if cfg == nil {
		return nil
	}
	roots := []string{core.InstanceDir(cfg)}
	if ws := strings.TrimSpace(cfg.Agent.Workspace); ws != "" {
		roots = append(roots, ws)
	}
	if p := strings.TrimSpace(configPath); p != "" {
		roots = append(roots, filepath.Dir(p))
	}
	return roots
}
