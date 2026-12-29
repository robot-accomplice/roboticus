package core

import (
	"strings"
	"testing"
	"time"
)

// A half-set or misspelled quiet window must be refused at load: silently ignoring it would
// let unasked messages arrive in hours the principal closed.
func TestParseQuietHours_RefusesWhatItCannotEnforce(t *testing.T) {
	for _, tc := range [][2]string{{"22:00", ""}, {"", "07:00"}, {"10pm", "07:00"}, {"22:00", "7"}} {
		if _, err := ParseQuietHours(tc[0], tc[1]); err == nil {
			t.Errorf("ParseQuietHours(%q, %q) accepted", tc[0], tc[1])
		}
	}
	if _, err := ParseQuietHours("22:00", ""); err == nil || !strings.Contains(err.Error(), "both") {
		t.Errorf("a half-set window must say both ends are needed, got %v", err)
	}
	q, err := ParseQuietHours("22:00", "07:00")
	if err != nil {
		t.Fatal(err)
	}
	at := func(h, m int) time.Time { return time.Date(2026, 12, 17, h, m, 0, 0, time.Local) }
	if !q.Contains(at(23, 0)) || !q.Contains(at(6, 59)) || q.Contains(at(7, 0)) || q.Contains(at(21, 59)) {
		t.Fatal("a window across midnight does not cover the right minutes")
	}
}

func TestAuthorityWarnings_OutreachWideningNeedsConfirmation(t *testing.T) {
	before := DefaultConfig().Agency
	before.QuietHoursStart, before.QuietHoursEnd = "22:00", "07:00"
	for name, mut := range map[string]func(*AgencyConfig){
		"enable":         func(c *AgencyConfig) { c.Outreach.Enabled = true },
		"raise cap":      func(c *AgencyConfig) { c.Outreach.MaxPerDay++ },
		"lower interval": func(c *AgencyConfig) { c.Outreach.MinIntervalMinutes-- },
		"add platform":   func(c *AgencyConfig) { c.Outreach.Platforms = []string{"telegram"} },
		"drop quiet":     func(c *AgencyConfig) { c.QuietHoursStart, c.QuietHoursEnd = "", "" },
		"shrink quiet":   func(c *AgencyConfig) { c.QuietHoursStart, c.QuietHoursEnd = "23:00", "06:00" },
		"empty window":   func(c *AgencyConfig) { c.QuietHoursEnd = "22:00" },
	} {
		after := before
		mut(&after)
		if len(authorityWarningsFromConfigChange(before, after)) == 0 {
			t.Errorf("%s: no authority warning", name)
		}
	}
	wider := before
	wider.QuietHoursStart, wider.QuietHoursEnd = "21:00", "08:00"
	if w := authorityWarningsFromConfigChange(before, wider); len(w) != 0 {
		t.Errorf("a wider quiet window tightens and must not warn: %v", w)
	}
}

func TestAuthorityWarnings_EarnedAutonomyNeedsConfirmation(t *testing.T) {
	before := DefaultConfig().Agency
	for name, mut := range map[string]func(*AgencyConfig){
		"enable":        func(c *AgencyConfig) { c.EarnedAutonomy.Enabled = true },
		"fewer answers": func(c *AgencyConfig) { c.EarnedAutonomy.MinDecisions-- },
		"lower rate":    func(c *AgencyConfig) { c.EarnedAutonomy.MinAcceptanceRate -= 0.1 },
	} {
		after := before
		mut(&after)
		if len(authorityWarningsFromConfigChange(before, after)) == 0 {
			t.Errorf("%s: no authority warning", name)
		}
	}
}
