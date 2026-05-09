package core

import "testing"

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
	if got := colored.CLIFieldLabel("Models", 10); got == "Models    " {
		t.Fatal("field label was not colorized with colors enabled")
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
	if got := plain.CLIFieldLabel("Models", 10); got != "Models    " {
		t.Fatalf("plain field label = %q", got)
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
