package core

import (
	"strings"
	"testing"
)

func TestThemeStatusIconsUseSemanticColors(t *testing.T) {
	colored := ResolveTheme(ColorAlways, ThemeCyberpunk)
	cases := []struct {
		name  string
		got   string
		plain string
	}{
		{"IconOk", colored.IconOk(), GlyphOK},
		{"IconGear", colored.IconGear(), GlyphGear},
		{"IconWarn", colored.IconWarn(), GlyphWarn},
		{"IconError", colored.IconError(), GlyphError},
	}
	for _, tc := range cases {
		if tc.got == tc.plain {
			t.Fatalf("%s was not colorized with colors enabled", tc.name)
		}
	}

	plainTheme := ResolveTheme(ColorNever, ThemeCyberpunk)
	if got := plainTheme.IconOk(); got != GlyphOK {
		t.Fatalf("plain IconOk = %q, want %q", got, GlyphOK)
	}
	if got := plainTheme.IconGear(); got != GlyphGear {
		t.Fatalf("plain IconGear = %q, want %q", got, GlyphGear)
	}
	if got := plainTheme.IconWarn(); got != GlyphWarn {
		t.Fatalf("plain IconWarn = %q, want %q", got, GlyphWarn)
	}
	if got := plainTheme.IconError(); got != GlyphError {
		t.Fatalf("plain IconError = %q, want %q", got, GlyphError)
	}
}

func TestIconGearUsesNeutralGrayNotMutedLabels(t *testing.T) {
	theme := ResolveTheme(ColorAlways, ThemeAiPurple)
	gear := theme.IconGear()
	muted := theme.CLIMuted(GlyphGear)
	if gear == muted {
		t.Fatalf("IconGear should not use CLIMuted lavender; gear=%q muted=%q", gear, muted)
	}
	if !strings.Contains(gear, GlyphGear) {
		t.Fatalf("IconGear = %q, want gear glyph", gear)
	}

	plain := ResolveTheme(ColorNever, ThemeAiPurple)
	if got := plain.IconGear(); got != GlyphGear {
		t.Fatalf("plain IconGear = %q, want %q", got, GlyphGear)
	}
}

func TestThemeCLIFieldLabelPadsByVisibleWidth(t *testing.T) {
	theme := ResolveTheme(ColorAlways, ThemeCyberpunk)
	coloredPrefix := theme.CLISuccess("✓ ")
	label := theme.CLIFieldLabel(coloredPrefix+"database_path", 20)
	if CLIVisibleWidth(label) != 20 {
		t.Fatalf("colored label visible width = %d, want 20: %q", CLIVisibleWidth(label), label)
	}

	plain := ResolveTheme(ColorNever, ThemeCyberpunk)
	if got := plain.CLIFieldLabel("database_path", 20); got != "database_path       " {
		t.Fatalf("plain padded label = %q", got)
	}
}

func TestThemeCLIGradeColorUsesGradient(t *testing.T) {
	theme := ResolveTheme(ColorAlways, ThemeCyberpunk)
	grades := []string{"A", "A-", "B", "B-", "C", "C-", "D", "D-", "F"}
	seen := map[string]string{}
	for _, grade := range grades {
		color := theme.CLIGradeColor(grade)
		if color == "" {
			t.Fatalf("grade %s has no color", grade)
		}
		if prior, ok := seen[color]; ok {
			t.Fatalf("grade %s reused color from %s; qualitative grades need a gradient", grade, prior)
		}
		seen[color] = grade
	}
}

func TestThemeCLIGradeColorDisabledWhenColorNever(t *testing.T) {
	theme := ResolveTheme(ColorNever, ThemeCyberpunk)
	if got := theme.CLIGradeColor("A"); got != "" {
		t.Fatalf("disabled grade color = %q, want empty", got)
	}
	if got := theme.CLIGrade("A"); got != "A" {
		t.Fatalf("disabled grade text = %q, want plain grade", got)
	}
}

func TestThemeCLIAccentAndMutedRespectColorMode(t *testing.T) {
	colored := ResolveTheme(ColorAlways, ThemeCyberpunk)
	if got := colored.CLIAccent("section"); got == "section" {
		t.Fatal("accent text was not colorized with colors enabled")
	}
	if got := colored.CLIMuted("label"); got == "label" {
		t.Fatal("muted text was not colorized with colors enabled")
	}

	plain := ResolveTheme(ColorNever, ThemeCyberpunk)
	if got := plain.CLIAccent("section"); got != "section" {
		t.Fatalf("disabled accent = %q, want plain text", got)
	}
	if got := plain.CLIMuted("label"); got != "label" {
		t.Fatalf("disabled muted = %q, want plain text", got)
	}
}

func TestThemeCLIPrimitivesRespectColorMode(t *testing.T) {
	colored := ResolveTheme(ColorAlways, ThemeCyberpunk)
	if got := colored.CLISectionTitle("Exercise plan"); got == CLISectionPrefix+"Exercise plan" {
		t.Fatal("section title was not colorized with colors enabled")
	}
	if got := colored.CLISectionLine("  ", "Exercise plan"); CLIVisibleWidth(got) != len([]rune("  "+CLISectionPrefix+"Exercise plan")) {
		t.Fatalf("section line visible width = %d text=%q", CLIVisibleWidth(got), got)
	}
	if got := colored.CLIFieldLabel("Models", 10); got == "Models    " {
		t.Fatal("field label was not colorized with colors enabled")
	}
	if got := colored.CLIFieldLine("    ", "Models", "1", 10); CLIVisibleWidth(got) != len("    Models     1") {
		t.Fatalf("field line visible width = %d text=%q", CLIVisibleWidth(got), got)
	}
	if got := colored.CLIRule(3); got == "───" {
		t.Fatal("rule was not colorized with colors enabled")
	}
	if got := colored.CLISuccess("PASS"); got == "PASS" {
		t.Fatal("success text was not colorized with colors enabled")
	}
	if got := colored.CLIError("FAIL"); got == "FAIL" {
		t.Fatal("error text was not colorized with colors enabled")
	}
	if got := colored.CLIWarn("WARN"); got == "WARN" {
		t.Fatal("warning text was not colorized with colors enabled")
	}

	plain := ResolveTheme(ColorNever, ThemeCyberpunk)
	if got := plain.CLISectionTitle("Exercise plan"); got != CLISectionPrefix+"Exercise plan" {
		t.Fatalf("plain section title = %q", got)
	}
	if got := plain.CLISectionLine("  ", "Exercise plan"); got != "  "+CLISectionPrefix+"Exercise plan" {
		t.Fatalf("plain section line = %q", got)
	}
	if got := plain.CLIFieldLabel("Models", 10); got != "Models    " {
		t.Fatalf("plain field label = %q", got)
	}
	if got := plain.CLIFieldLine("    ", "Models", "1", 10); got != "    Models     1" {
		t.Fatalf("plain field line = %q", got)
	}
	if got := plain.CLIRule(3); got != "───" {
		t.Fatalf("plain rule = %q", got)
	}
	if got := plain.CLISuccess("PASS"); got != "PASS" {
		t.Fatalf("plain success = %q", got)
	}
	if got := plain.CLIError("FAIL"); got != "FAIL" {
		t.Fatalf("plain error = %q", got)
	}
	if got := plain.CLIWarn("WARN"); got != "WARN" {
		t.Fatalf("plain warning = %q", got)
	}
}

func TestCLIWrapFieldUsesVisibleWidth(t *testing.T) {
	theme := ResolveTheme(ColorAlways, ThemeCyberpunk)
	wrapped := CLIWrapField(theme.CLIRoleLabel("assistant")+"one two three four", 16)
	if len(wrapped) < 2 {
		t.Fatalf("expected wrapped colored role label, got %#v", wrapped)
	}
	for _, line := range wrapped {
		if CLIVisibleWidth(line) > 16 {
			t.Fatalf("wrapped line visible width %d exceeds 16: %q", CLIVisibleWidth(line), line)
		}
	}
	if got := CLIStripANSI(wrapped[0]); got != "assistant: one" {
		t.Fatalf("first wrapped line = %q", got)
	}
}

func TestCLIWrapFieldSplitsLongUncoloredTokens(t *testing.T) {
	wrapped := CLIWrapField("abcdefghij", 4)
	want := []string{"abcd", "efgh", "ij"}
	if len(wrapped) != len(want) {
		t.Fatalf("wrapped = %#v, want %#v", wrapped, want)
	}
	for i := range want {
		if wrapped[i] != want[i] {
			t.Fatalf("wrapped[%d] = %q, want %q", i, wrapped[i], want[i])
		}
	}
}

func TestThemeCLITableAlignsHeadersAndNumericColumns(t *testing.T) {
	theme := ResolveTheme(ColorNever, ThemeCyberpunk)
	table := theme.CLITable("  ", []CLITableColumn{
		{Header: "MODEL"},
		{Header: "ROWS", Align: CLIAlignRight},
	}, [][]string{
		{"a", "7"},
		{"long-model", "35"},
	})
	want := "  MODEL       ROWS\n  ────────────────\n  a              7\n  long-model    35"
	if table != want {
		t.Fatalf("table =\n%q\nwant=\n%q", table, want)
	}
}

func TestThemeCLITableAccountsForColoredCells(t *testing.T) {
	theme := ResolveTheme(ColorAlways, ThemeCyberpunk)
	table := theme.CLITable("", []CLITableColumn{
		{Header: "STATE"},
		{Header: "Q", Align: CLIAlignRight},
	}, [][]string{
		{theme.CLISuccess("PASS"), "0.86"},
		{theme.CLIError("FAIL"), "--"},
	})
	for _, line := range strings.Split(table, "\n") {
		if CLIVisibleWidth(line) == 0 {
			t.Fatalf("empty visible table line: %q", line)
		}
	}
	if !strings.Contains(CLIStripANSI(table), "STATE     Q") {
		t.Fatalf("table did not preserve visible header alignment: %q", CLIStripANSI(table))
	}
}
