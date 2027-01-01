package configcmd

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"roboticus/internal/appstate"
)

// The listing exists so an operator can see what an app still needs without exposing a credential.
// A secret that reached the output would put a live key into a terminal scrollback or a pasted log.
func TestAppsSettings_ListMarksUnsetAndNeverPrintsSecret(t *testing.T) {
	env := testSettingsEnv(t)
	ctx := context.Background()
	const secret = "lin_api_SHOULD_NOT_APPEAR"
	if err := env.set(ctx, "linear.api_key", secret, sourceCLIConfig); err != nil {
		t.Fatal(err)
	}
	if err := env.set(ctx, "linear.team_id", "T1", sourceCLIConfig); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := env.listSettings(ctx, &out); err != nil {
		t.Fatal(err)
	}
	got := out.String()
	if strings.Contains(got, secret) {
		t.Fatalf("listing leaked the secret value:\n%s", got)
	}
	for _, want := range []string{settingValueRedacted, "T1"} {
		if !strings.Contains(got, want) {
			t.Fatalf("listing is missing %q:\n%s", want, got)
		}
	}
	for _, line := range strings.Split(got, "\n") {
		if strings.HasPrefix(line, "digest.hour") && !strings.Contains(line, settingValueUnset) {
			t.Fatalf("unset setting must show %s, got %q", settingValueUnset, line)
		}
	}
}

// An operator who mistypes the app id must learn which ids are valid instead of seeing an empty list.
func TestAppsSettings_UnknownAppNamesInstalledApps(t *testing.T) {
	apps := []appstate.InstalledApp{{Name: "ea"}, {Name: "ops"}}
	_, err := findInstalledApp(apps, "nope")
	if err == nil || !strings.Contains(err.Error(), "ea, ops") {
		t.Fatalf("unknown app must be refused and name installed apps, got %v", err)
	}
	if _, err := findInstalledApp(nil, "nope"); err == nil || !strings.Contains(err.Error(), "no apps are installed") {
		t.Fatalf("empty registry must say no apps are installed, got %v", err)
	}
}
