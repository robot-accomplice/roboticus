package core

import (
	"reflect"
	"sort"
	"strings"
)

// knownConfigSections is the set of real top-level [section] names, derived by
// reflection over the Config struct's toml tags so it can never drift from the
// struct definition. It is broader than isMutableConfigSection (which gates the
// dashboard section API): this is every section that exists at all.
var knownConfigSections = func() map[string]bool {
	m := map[string]bool{}
	t := reflect.TypeOf(Config{})
	for i := 0; i < t.NumField(); i++ {
		if tag := t.Field(i).Tag.Get("toml"); tag != "" {
			if name := strings.Split(tag, ",")[0]; name != "" && name != "-" {
				m[name] = true
			}
		}
	}
	return m
}()

// IsKnownConfigSection reports whether name is a real top-level config section.
// A config-set for an unknown section (e.g. a case/whitespace/homoglyph variant of
// a real one) writes an inert phantom key the typed unmarshal silently discards, so
// callers use this to refuse rather than report a misleading success.
func IsKnownConfigSection(name string) bool { return knownConfigSections[name] }

// --- Sections configured but switched off ---
// InertSection is a config section the operator has configured while leaving it switched OFF.
type InertSection struct {
	// Section is the TOML section name, e.g. "browser".
	Section string
	// EnableKey is the dotted key that would switch it on, e.g. "browser.enabled".
	EnableKey string
	// SettingCount is how many non-default settings the section carries, which is the evidence that
	// it was configured deliberately rather than left untouched.
	SettingCount int
}

// PopulatedButDisabledSections finds every config section that carries deliberate settings while its
// own enable flag is false or absent.
//
// THE DEFECT THIS CLOSES (KOP-148 (#385)): a fully-populated [browser] section with backend, cdp_port,
// profile_dir, headless and timeout_seconds all set, but no `enabled` key, registered ZERO browser
// tools. Nothing said so. The agent reported it had no browser, which invited the wrong diagnosis
// entirely - a broken tool, a bad model, a missing dependency - when the cause was one absent
// boolean. It cost a release-gate run: the agent searched, found suitable listings, then correctly
// reported it could not apply.
//
// The failure is silent AND it reads as configured, which is the worst combination: the presence of
// every other knob implies the feature is on.
//
// DETECTED BY REFLECTION, not a registry. 31 config sections carry an Enabled flag, and a
// hand-maintained list of them would drift exactly the way the advice strings did - the next section
// added is the one nobody remembers to enrol. Comparing each section against DefaultConfig covers all
// of them, and every section added later, with nothing to keep current.
//
// It ADVISES and never restricts: an operator may be staging configuration for later, and switching a
// subsystem on for them would be parenting. Naming the key is the whole job.
//
// KNOWN LIMIT, stated rather than implied: this reads the PARSED config, so a section written out
// entirely with default values is indistinguishable from an absent one and is not flagged. What it
// catches is a section carrying at least one deliberate, non-default setting, which is the strong
// signal and the one the observed failure had. Catching the weaker case would mean reading the raw
// TOML for key presence; that is a separate change and this comment is the record that it was not
// done, not an omission.
func PopulatedButDisabledSections(cfg Config) []InertSection {
	defaults := DefaultConfig()
	cfgVal, defVal := reflect.ValueOf(cfg), reflect.ValueOf(defaults)
	cfgType := cfgVal.Type()

	var out []InertSection
	for i := 0; i < cfgType.NumField(); i++ {
		field := cfgType.Field(i)
		if field.PkgPath != "" { // unexported
			continue
		}
		section := cfgVal.Field(i)
		if section.Kind() != reflect.Struct {
			continue
		}
		enabled := section.FieldByName("Enabled")
		if !enabled.IsValid() || enabled.Kind() != reflect.Bool || enabled.Bool() {
			continue // no enable flag, or already on: nothing inert about it
		}
		name := tomlSectionName(field)
		if name == "" {
			continue
		}
		if n := nonDefaultSettingCount(section, defVal.Field(i)); n > 0 {
			out = append(out, InertSection{Section: name, EnableKey: name + ".enabled", SettingCount: n})
		}
	}
	// Deterministic order: a boot warning that reorders between runs looks like new information.
	sort.Slice(out, func(a, b int) bool { return out[a].Section < out[b].Section })
	return out
}

// nonDefaultSettingCount counts the settings in a section that differ from their shipped default,
// ignoring the enable flag itself. Comparing against the default is what separates "configured and
// left off" from "never touched": an untouched disabled section is the normal state on most instances
// and must not warn, or the signal drowns in noise on every boot.
func nonDefaultSettingCount(section, defaults reflect.Value) int {
	t := section.Type()
	count := 0
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" || f.Name == "Enabled" {
			continue
		}
		if !reflect.DeepEqual(section.Field(i).Interface(), defaults.Field(i).Interface()) {
			count++
		}
	}
	return count
}

// tomlSectionName reads the section's TOML name from its struct tag, which is the name the operator
// actually types. Deriving it from the Go field name would drift from the file the advice refers to.
func tomlSectionName(field reflect.StructField) string {
	tag := field.Tag.Get("toml")
	if tag == "" {
		return ""
	}
	if idx := strings.IndexByte(tag, ','); idx >= 0 {
		tag = tag[:idx]
	}
	tag = strings.TrimSpace(tag)
	if tag == "-" {
		return ""
	}
	return tag
}
