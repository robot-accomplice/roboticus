package configcmd

import (
	"bytes"
	"context"
	"strings"
	"testing"
)

// An operator must see, without a running daemon, which feature is blocked and by which keys.
// A feature whose settings are all set must read ready and name no key.
func TestPrintFeatures_ReadyAndBlockedWithMissingKeys(t *testing.T) {
	env := testSettingsEnv(t)
	ctx := context.Background()
	if err := env.set(ctx, "digest.hour", "7", sourceCLIConfig); err != nil {
		t.Fatal(err)
	}
	if err := env.set(ctx, "linear.team_id", "T1", sourceCLIConfig); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := env.printFeatures(ctx, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("want header + 2 features, got:\n%s", out.String())
	}
	linear, digest := strings.Fields(lines[1]), strings.Fields(lines[2])
	if linear[0] != "linear_sync" || linear[1] != featureStateBlocked || linear[2] != "linear.api_key" || len(linear) != 3 {
		t.Fatalf("linear_sync must be blocked on linear.api_key only: %q", lines[1])
	}
	if digest[0] != "digest" || digest[1] != featureStateReady || digest[2] != "-" {
		t.Fatalf("digest must be ready: %q", lines[2])
	}
}

func TestPrintFeatures_NoDeclaredSettings(t *testing.T) {
	env := testSettingsEnv(t)
	env.decls = nil
	var out bytes.Buffer
	if err := env.printFeatures(context.Background(), &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "declares no settings") {
		t.Fatalf("got %q", out.String())
	}
}
