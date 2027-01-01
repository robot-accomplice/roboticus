package configstate

import (
	"context"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/keystore"
	"roboticus/internal/testutil"
)

var (
	declTeam   = AppSettingDecl{Key: "linear.team_id", Type: SettingTypeString, Description: "team", Feature: "linear_sync"}
	declKey    = AppSettingDecl{Key: "linear.api_key", Type: SettingTypeSecret, Description: "key", Feature: "linear_sync"}
	declLimit  = AppSettingDecl{Key: "linear.page_size", Type: SettingTypeInt, Description: "page", Feature: "linear_sync"}
	declFlag   = AppSettingDecl{Key: "mail.enabled", Type: SettingTypeBool, Description: "flag", Feature: "mail"}
	allDecls   = []AppSettingDecl{declTeam, declKey, declLimit, declFlag}
	testActor  = "tester"
	testSource = "cli_config"
)

func unlockedKeystore(t *testing.T) *keystore.Keystore {
	t.Helper()
	ks, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "ks.enc"), Passphrase: "pw"})
	if err != nil {
		t.Fatal(err)
	}
	return ks
}

func auditRows(t *testing.T, store *db.Store, key string) (n int, value *string, redacted int, actor, source string) {
	t.Helper()
	rows, err := store.QueryContext(context.Background(),
		`SELECT value, value_redacted, actor, source FROM setting_audit WHERE key = ?`, key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		n++
		if err := rows.Scan(&value, &redacted, &actor, &source); err != nil {
			t.Fatal(err)
		}
	}
	return
}

func storedValue(t *testing.T, store *db.Store, key string) (string, bool) {
	t.Helper()
	var v string
	err := db.NewRouteQueries(store).GetRuntimeSetting(context.Background(), AppSettingPrefix+key).Scan(&v)
	return v, err == nil
}

// Every set must leave exactly one audit row naming key, value, actor and source. Without it the
// operator cannot answer who changed a setting an app feature depends on.
func TestSetAppSetting_WritesOneAuditRowPerSet(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if err := SetAppSetting(ctx, store, nil, declTeam, "ENG", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	n, val, redacted, actor, source := auditRows(t, store, declTeam.Key)
	if n != 1 || val == nil || *val != "ENG" || redacted != 0 || actor != testActor || source != testSource {
		t.Fatalf("audit row wrong: n=%d val=%v redacted=%d actor=%q source=%q", n, val, redacted, actor, source)
	}
	if v, ok := storedValue(t, store, declTeam.Key); !ok || v != "ENG" {
		t.Fatalf("runtime_settings value = %q ok=%v", v, ok)
	}
	if err := SetAppSetting(ctx, store, nil, declTeam, "OPS", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	if n, _, _, _, _ := auditRows(t, store, declTeam.Key); n != 2 {
		t.Fatalf("second set must add a second audit row, got %d", n)
	}
}

// A secret must reach only the keystore. If the plain value leaked into runtime_settings or the
// audit row it would sit unencrypted in a file the keystore exists to protect.
func TestSetAppSetting_SecretNeverReachesDatabase(t *testing.T) {
	store := testutil.TempStore(t)
	ks := unlockedKeystore(t)
	const secret = "lin_api_SUPERSECRET"
	if err := SetAppSetting(context.Background(), store, ks, declKey, secret, testActor, testSource); err != nil {
		t.Fatal(err)
	}
	if got := ks.GetOrEmpty(AppSettingPrefix + declKey.Key); got != secret {
		t.Fatalf("keystore value = %q", got)
	}
	v, ok := storedValue(t, store, declKey.Key)
	if !ok || strings.Contains(v, secret) {
		t.Fatalf("runtime_settings must hold only a reference, got %q ok=%v", v, ok)
	}
	n, val, redacted, _, _ := auditRows(t, store, declKey.Key)
	if n != 1 || val != nil || redacted != 1 {
		t.Fatalf("secret audit row must have no value and value_redacted=1: n=%d val=%v redacted=%d", n, val, redacted)
	}
}

func TestSetAppSetting_LockedKeystoreFailsAndWritesNothing(t *testing.T) {
	t.Setenv("ROBOTICUS_MASTER_KEY", "")
	store := testutil.TempStore(t)
	locked, err := keystore.OpenKeystore(keystore.KeystoreConfig{Path: filepath.Join(t.TempDir(), "ks.enc")})
	if err != nil {
		t.Fatal(err)
	}
	for name, ks := range map[string]*keystore.Keystore{"nil": nil, "locked": locked} {
		err := SetAppSetting(context.Background(), store, ks, declKey, "x", testActor, testSource)
		if err == nil || !strings.Contains(err.Error(), "keystore") {
			t.Fatalf("%s: want a clear keystore error, got %v", name, err)
		}
	}
	if n, _, _, _, _ := auditRows(t, store, declKey.Key); n != 0 {
		t.Fatal("a failed secret set must not write an audit row")
	}
	if _, ok := storedValue(t, store, declKey.Key); ok {
		t.Fatal("a failed secret set must not write runtime_settings")
	}
}

func TestSetAppSetting_RejectsBadValues(t *testing.T) {
	store := testutil.TempStore(t)
	cases := []struct {
		name  string
		decl  AppSettingDecl
		value string
	}{
		{"int not a number", declLimit, "ten"},
		{"int float", declLimit, "1.5"},
		{"bool not a bool", declFlag, "maybe"},
		{"string empty", declTeam, ""},
		{"string blank", declTeam, "   "},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := SetAppSetting(context.Background(), store, nil, c.decl, c.value, testActor, testSource); err == nil {
				t.Fatal("bad value accepted")
			}
			if n, _, _, _, _ := auditRows(t, store, c.decl.Key); n != 0 {
				t.Fatal("rejected value wrote an audit row")
			}
		})
	}
	if err := SetAppSetting(context.Background(), store, nil, declLimit, "25", testActor, testSource); err != nil {
		t.Fatalf("valid int refused: %v", err)
	}
	if err := SetAppSetting(context.Background(), store, nil, declFlag, "true", testActor, testSource); err != nil {
		t.Fatalf("valid bool refused: %v", err)
	}
}

func TestSetAppSetting_RequiresActorAndSource(t *testing.T) {
	store := testutil.TempStore(t)
	if err := SetAppSetting(context.Background(), store, nil, declTeam, "ENG", "", testSource); err == nil {
		t.Fatal("empty actor accepted")
	}
	if err := SetAppSetting(context.Background(), store, nil, declTeam, "ENG", testActor, ""); err == nil {
		t.Fatal("empty source accepted")
	}
}

// The value and its audit row commit together. If the audit insert fails, the value must stay as
// it was: a change with no evidence of who made it is exactly what the audit exists to prevent.
func TestSetAppSetting_FailedAuditLeavesValueUnchanged(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if err := SetAppSetting(ctx, store, nil, declTeam, "ENG", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecContext(ctx, `CREATE TRIGGER fail_audit BEFORE INSERT ON setting_audit
		BEGIN SELECT RAISE(ABORT, 'audit down'); END`); err != nil {
		t.Fatal(err)
	}
	if err := SetAppSetting(ctx, store, nil, declTeam, "OPS", testActor, testSource); err == nil {
		t.Fatal("set succeeded although the audit insert failed")
	}
	if v, _ := storedValue(t, store, declTeam.Key); v != "ENG" {
		t.Fatalf("value changed to %q although the audit insert failed", v)
	}
}

// FeatureReady must list exactly the unset keys of that feature: not keys of another feature, and
// not keys that are already set.
func TestFeatureReady_ListsExactlyTheMissingKeys(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	ks := unlockedKeystore(t)

	missing, err := FeatureReady(ctx, store, allDecls, "linear_sync")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"linear.team_id", "linear.api_key", "linear.page_size"}
	if !reflect.DeepEqual(missing, want) {
		t.Fatalf("missing = %v, want %v", missing, want)
	}

	if err := SetAppSetting(ctx, store, nil, declTeam, "ENG", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	if err := SetAppSetting(ctx, store, ks, declKey, "s", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	missing, _ = FeatureReady(ctx, store, allDecls, "linear_sync")
	if !reflect.DeepEqual(missing, []string{"linear.page_size"}) {
		t.Fatalf("after setting two keys, missing = %v", missing)
	}
	if err := SetAppSetting(ctx, store, nil, declLimit, "10", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	if missing, _ = FeatureReady(ctx, store, allDecls, "linear_sync"); len(missing) != 0 {
		t.Fatalf("feature must be ready, missing = %v", missing)
	}
	if missing, _ = FeatureReady(ctx, store, allDecls, "mail"); !reflect.DeepEqual(missing, []string{"mail.enabled"}) {
		t.Fatalf("other feature must be unaffected, missing = %v", missing)
	}
}

func TestAppSettingStatuses_NeverCarriesValue(t *testing.T) {
	store := testutil.TempStore(t)
	ks := unlockedKeystore(t)
	if err := SetAppSetting(context.Background(), store, ks, declKey, "topsecret", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	st, err := AppSettingStatuses(context.Background(), store, allDecls)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range st {
		if s.Decl.Key == declKey.Key && !s.Set {
			t.Fatal("secret key reported unset after set")
		}
		if s.Decl.Key == declTeam.Key && s.Set {
			t.Fatal("unset key reported set")
		}
	}
}

// FeatureStates is the one read every feature report uses. Each feature appears once, in the order
// it is first declared, and its Missing list must equal what FeatureReady says for that feature.
func TestFeatureStates_OncePerFeatureInDeclarationOrderAndAgreesWithFeatureReady(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	if err := SetAppSetting(ctx, store, nil, declFlag, "true", testActor, testSource); err != nil {
		t.Fatal(err)
	}
	states, err := FeatureStates(ctx, store, allDecls)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range states {
		names = append(names, s.Feature)
		want, err := FeatureReady(ctx, store, allDecls, s.Feature)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(s.Missing, want) {
			t.Fatalf("%s: FeatureStates missing %v, FeatureReady %v", s.Feature, s.Missing, want)
		}
	}
	if !reflect.DeepEqual(names, []string{"linear_sync", "mail"}) {
		t.Fatalf("features = %v, want each once in declaration order", names)
	}
	if states[0].Ready() || !states[1].Ready() {
		t.Fatalf("linear_sync must be blocked and mail ready: %+v", states)
	}
}
