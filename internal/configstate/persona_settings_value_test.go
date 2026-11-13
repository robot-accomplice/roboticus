package configstate

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"kopos/internal/core"
	"kopos/testutil"
)

// A feature name no manifest declares must be an error, never "ready". Otherwise a typo in
// requires_feature, or an app that is not installed, would run its skill or job ungated.
func TestFeatureReady_UndeclaredFeatureFailsClosed(t *testing.T) {
	store := testutil.TempStore(t)
	missing, err := FeatureReady(context.Background(), store, allDecls, "linear_snyc")
	if !errors.Is(err, ErrUndeclaredFeature) || len(missing) != 0 {
		t.Fatalf("FeatureReady = %v, %v; want ErrUndeclaredFeature", missing, err)
	}
	if got := err.Error(); !strings.Contains(got, "linear_snyc") {
		t.Fatalf("error must name the feature: %q", got)
	}
	_, err = NewFeatureGate(store, nil).FeatureReady(context.Background(), "linear_sync")
	if !errors.Is(err, ErrUndeclaredFeature) {
		t.Fatalf("gate with no declarations must fail closed, got %v", err)
	}
}

// Persona code reads thresholds and policy through PersonaSettingValue; the value must round trip.
func TestPersonaSettingValue_NonSecretRoundTripAndUnset(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if v, set, err := PersonaSettingValue(ctx, store, nil, declLimit); err != nil || set || v != "" {
		t.Fatalf("unset = %q, %v, %v; want empty, false, nil", v, set, err)
	}
	if err := SetPersonaSetting(ctx, store, nil, declLimit, "42", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	v, set, err := PersonaSettingValue(ctx, store, nil, declLimit)
	if err != nil || !set || v != "42" {
		t.Fatalf("got %q, %v, %v; want 42, true, nil", v, set, err)
	}
}

// A secret resolves through the keystore. The database holds only a reference.
func TestPersonaSettingValue_SecretRoundTripThroughKeystore(t *testing.T) {
	store := testutil.TempStore(t)
	ks := unlockedKeystore(t)
	ctx := context.Background()
	if v, set, err := PersonaSettingValue(ctx, store, ks, declKey); err != nil || set || v != "" {
		t.Fatalf("unset secret = %q, %v, %v", v, set, err)
	}
	if err := SetPersonaSetting(ctx, store, ks, declKey, "lin_secret", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	v, set, err := PersonaSettingValue(ctx, store, ks, declKey)
	if err != nil || !set || v != "lin_secret" {
		t.Fatalf("got %q, %v, %v; want the secret", v, set, err)
	}
}

// A locked or missing keystore must be an error. An empty value would let a caller treat a
// secret as blank and carry on.
func TestPersonaSettingValue_SecretWithLockedKeystoreErrors(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if err := SetPersonaSetting(ctx, store, unlockedKeystore(t), declKey, "lin_secret", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	locked, err := core.OpenKeystore(core.KeystoreConfig{Path: filepath.Join(t.TempDir(), "ks.enc")})
	if err != nil {
		t.Fatal(err)
	}
	for name, ks := range map[string]*core.Keystore{"nil": nil, "locked": locked, "missing entry": unlockedKeystore(t)} {
		v, set, err := PersonaSettingValue(ctx, store, ks, declKey)
		if err == nil || v != "" || set {
			t.Fatalf("%s: got %q, %v, %v; want an error and no value", name, v, set, err)
		}
	}
}
