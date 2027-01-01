// Code organization: part of package daemon, split from daemon_build.go (~500-line cap).
package daemon

import (
	"fmt"
	"os"
	"strings"

	"github.com/rs/zerolog/log"

	"roboticus/internal/core"
)

// warnUnsupportedConfigKeys tells the operator, at boot, when their config file contains keys the
// runtime cannot read.
//
// toml.Unmarshal silently drops any key matching no struct field, so a typo, a key removed in an
// earlier version, or one renamed under a new name looks configured and does nothing. Nothing said
// so, which is why this exists: on the operator's own prod config the detector immediately found
// planner.max_normalization_retries (zero occurrences anywhere in source) and skills.network_allowed
// (KOP-85 (#318)'s removed phantom knob, whose dashboard control still advertises outbound network access for
// plugin scripts with nothing behind it). A security-adjacent setting reading as configured while
// having no reader is the worst version of this class.
//
// Reads the file rather than inspecting the parsed Config, because by the time Config exists the
// unknown keys are already gone -- that is the defect. A read failure is SILENT here: boot has
// already loaded this file successfully, so a failure now is a race or a permissions oddity rather
// than an operator error, and an advisory about the advisory would be noise.
//
// ADVISES and does not restrict, per the same rule as its sibling: it never edits the operator's
// config. `roboticus mechanic repair` comments the keys out. Each key is described by what it actually
// does (core.ClassifyUnsupportedKeys): a deprecated key the loader still converts is NOT inert, and
// telling the operator to remove it would lose the setting.
func warnUnsupportedConfigKeys(configPath string) {
	if strings.TrimSpace(configPath) == "" {
		return
	}
	data, err := os.ReadFile(configPath)
	if err != nil {
		return
	}
	classified, err := core.ClassifyUnsupportedKeys(data)
	if err != nil || len(classified) == 0 {
		return
	}
	keys := make([]string, 0, len(classified))
	found := make([]string, 0, len(classified))
	for _, u := range classified {
		keys = append(keys, u.Key)
		found = append(found, u.Found())
	}
	const msg = "the configuration file has keys this version does not read under that name; " +
		"`roboticus mechanic repair` comments them out and changes no effective value"
	bootAdvisory(fmt.Sprintf("%s: %s", msg, strings.Join(found, "; ")), func() {
		log.Warn().
			Strs("unsupported_keys", keys).
			Strs("effects", found).
			Int("count", len(keys)).
			Str("config", configPath).
			Msg(msg)
	})
}

// warnPopulatedButDisabledSections tells the operator, at boot, when they have configured a subsystem
// and left it switched off.
//
// The failure this surfaces is silent and reads as configured, which is the worst combination: a
// [browser] section carrying backend, cdp_port, profile_dir, headless and timeout_seconds but no
// `enabled` key registered ZERO browser tools, and nothing said so. The agent reported having no
// browser, which invites diagnosing a broken tool or a bad model rather than one absent boolean
// (KOP-148 (#385)).
//
// One aggregated line rather than one per section: with 31 sections carrying an enable flag, a line
// each would be noise on a rich config, and noise is how a real warning gets scrolled past. It
// ADVISES and does not restrict - staging configuration for later is legitimate, and enabling a
// subsystem on the operator's behalf would be parenting.
func warnPopulatedButDisabledSections(cfg *core.Config) {
	if cfg == nil {
		return
	}
	inert := core.PopulatedButDisabledSections(*cfg)
	if len(inert) == 0 {
		return
	}
	keys := make([]string, 0, len(inert))
	for _, s := range inert {
		keys = append(keys, s.EnableKey)
	}
	const msg = "some subsystems are configured but switched off, so their capabilities are absent even though the settings look complete: set the named key to true to activate one, or leave it if you are staging the configuration for later"
	bootAdvisory(fmt.Sprintf("%s %v", msg, keys), func() {
		log.Warn().
			Strs("enable_keys", keys).
			Int("sections", len(inert)).
			Msg(msg)
	})
}

// warnUntrustedTaintOff says at boot that this agent turned off the turn-taint gate (KOP-311).
// With it off, a turn that read mail, a web page or a Slack message can run bash, and a send can
// take a recipient from that text without the operator seeing where it came from.
func warnUntrustedTaintOff(cfg *core.Config) {
	if cfg == nil || cfg.Security.UntrustedTaint {
		return
	}
	const msg = "security.untrusted_taint=false: a turn that read mail, calendar, web, Slack or MCP text can run dangerous tools, and an outward tool can take an argument from that text without approval. Set security.untrusted_taint=true to turn the gate on."
	bootAdvisory(msg, func() {
		log.Warn().Bool("untrusted_taint", false).Msg(msg)
	})
}
