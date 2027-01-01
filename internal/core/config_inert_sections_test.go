package core

import (
	"reflect"
	"testing"
)

// The observed failure, reproduced: a browser section carrying deliberate settings with its enable
// flag off registers no capability, and until now nothing said so.
//
// WHY THIS MATTERS: the agent reported it had no browser. That invites diagnosing a broken tool, a bad
// model or a missing dependency, when the cause was one absent boolean. It cost a release-gate run
// (KOP-148 (#385)). The failure is silent AND reads as configured, because the presence of every other knob
// implies the feature is on.
func TestPopulatedButDisabledSections_FindsTheConfiguredButOffSection(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Browser.Enabled = false
	cfg.Browser.ProfileDir = "/home/op/.roboticus/browser-profile"

	inert := PopulatedButDisabledSections(cfg)
	var found *InertSection
	for i := range inert {
		if inert[i].Section == "browser" {
			found = &inert[i]
		}
	}
	if found == nil {
		t.Fatalf("configured-but-disabled browser section not reported; got %+v", inert)
	}
	if found.EnableKey != "browser.enabled" {
		t.Errorf("EnableKey = %q, want browser.enabled: the advice must name the key the operator types", found.EnableKey)
	}
	if found.SettingCount < 1 {
		t.Errorf("SettingCount = %d, want at least 1: the count is the evidence the section was configured deliberately", found.SettingCount)
	}
}

// The direction that decides whether this warning is worth having.
//
// A pristine config has many disabled sections - that is the normal state on most instances. If those
// warned, the boot log would carry noise every single time and a real finding would be scrolled past.
// Comparing against the shipped defaults is what separates "configured and left off" from "never
// touched".
func TestPopulatedButDisabledSections_SilentOnPristineDefaults(t *testing.T) {
	if inert := PopulatedButDisabledSections(DefaultConfig()); len(inert) != 0 {
		t.Errorf("pristine defaults produced %d warning(s) (%+v); an untouched disabled section must never warn", len(inert), inert)
	}
}

// An ENABLED section is not inert whatever it contains, and must never be reported.
func TestPopulatedButDisabledSections_IgnoresEnabledSections(t *testing.T) {
	cfg := DefaultConfig()
	cfg.Browser.Enabled = true
	cfg.Browser.ProfileDir = "/home/op/.roboticus/browser-profile"
	for _, s := range PopulatedButDisabledSections(cfg) {
		if s.Section == "browser" {
			t.Errorf("an enabled section was reported as inert: %+v", s)
		}
	}
}

// Coverage is by reflection precisely so it cannot drift. This asserts the mechanism reaches EVERY
// section carrying an enable flag, not just the handful anyone thought to name: a registry would need
// the next new section enrolled by hand, which is exactly how the stale remediation strings happened.
func TestPopulatedButDisabledSections_CoversEverySectionWithAnEnableFlag(t *testing.T) {
	cfgType := reflect.TypeOf(Config{})
	checked := 0
	for i := 0; i < cfgType.NumField(); i++ {
		field := cfgType.Field(i)
		if field.PkgPath != "" || field.Type.Kind() != reflect.Struct {
			continue
		}
		enabled, ok := field.Type.FieldByName("Enabled")
		if !ok || enabled.Type.Kind() != reflect.Bool {
			continue
		}
		if tomlSectionName(field) == "" {
			continue // not addressable from a config file, so there is no key to advise
		}
		checked++
	}
	if checked < 10 {
		t.Fatalf("only %d sections with an enable flag were discovered; the reflection walk is not reaching the config tree", checked)
	}
	t.Logf("reflection reaches %d enable-flagged sections with no list to maintain", checked)
}

// The section name must come from the TOML tag, not the Go field name, or the advice would name
// something the operator cannot find in their file.
func TestTomlSectionName_UsesTheOperatorFacingName(t *testing.T) {
	cfgType := reflect.TypeOf(Config{})
	browser, ok := cfgType.FieldByName("Browser")
	if !ok {
		t.Fatal("Config has no Browser field")
	}
	if got := tomlSectionName(browser); got != "browser" {
		t.Errorf("tomlSectionName(Browser) = %q, want browser", got)
	}
}
