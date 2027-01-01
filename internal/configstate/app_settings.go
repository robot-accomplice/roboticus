package configstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"roboticus/internal/db"
	"roboticus/internal/keystore"
)

// AppSettingPrefix namespaces app-declared settings in runtime_settings (and in the keystore) so
// they cannot collide with engine-internal keys such as routing_profile.
const AppSettingPrefix = "app_setting."

// keystoreRefPrefix marks a runtime_settings value that is a pointer to the keystore, never a
// secret.
const keystoreRefPrefix = "keystore:"

// SetAppSetting is the ONE write path for app-declared settings. It validates value against the
// declared type, stores a secret in the keystore (never in the database), then writes the value
// and its audit row in a single transaction. No REST route may call it: the authority-bearing
// configuration rule allows only local CLI and dashboard-ws callers.
//
// For a secret the keystore is written FIRST. If the database transaction then fails, the new
// secret is already in the keystore but no reference or audit row exists, so the setting still
// reads as unset and the returned error says so.
func SetAppSetting(ctx context.Context, store *db.Store, ks *keystore.Keystore, decl AppSettingDecl, value, actor, source string) error {
	if strings.TrimSpace(actor) == "" || strings.TrimSpace(source) == "" {
		return fmt.Errorf("set %q: actor and source are required for the audit trail", decl.Key)
	}
	if err := validateAppSettingValue(decl, value); err != nil {
		return err
	}
	w := db.AppSettingWrite{Key: decl.Key, RuntimeKey: AppSettingPrefix + decl.Key, Actor: actor, Source: source}
	if decl.Type == SettingTypeSecret {
		if ks == nil || !ks.IsUnlocked() {
			return fmt.Errorf("set %q: the keystore is locked or unavailable, so a secret cannot be stored (set ROBOTICUS_MASTER_KEY or use the machine keystore)", decl.Key)
		}
		name := AppSettingPrefix + decl.Key
		if err := ks.Set(name, value); err != nil {
			return fmt.Errorf("set %q: keystore: %w", decl.Key, err)
		}
		if err := ks.Save(); err != nil {
			return fmt.Errorf("set %q: keystore save: %w", decl.Key, err)
		}
		w.StoredValue = keystoreRefPrefix + name
		w.Redacted = true
	} else {
		w.StoredValue = value
		w.AuditValue = &value
	}
	if err := db.WriteAppSetting(ctx, store, w); err != nil {
		if decl.Type == SettingTypeSecret {
			return fmt.Errorf("set %q: the secret reached the keystore but recording it failed, so the setting still reads as unset: %w", decl.Key, err)
		}
		return fmt.Errorf("set %q: %w", decl.Key, err)
	}
	return nil
}

func validateAppSettingValue(decl AppSettingDecl, value string) error {
	switch decl.Type {
	case SettingTypeInt:
		if _, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err != nil {
			return fmt.Errorf("setting %q must be an integer, got %q", decl.Key, value)
		}
	case SettingTypeBool:
		if _, err := strconv.ParseBool(strings.TrimSpace(value)); err != nil {
			return fmt.Errorf("setting %q must be true or false, got %q", decl.Key, value)
		}
	case SettingTypeString, SettingTypeSecret:
		if strings.TrimSpace(value) == "" {
			return fmt.Errorf("setting %q must not be empty", decl.Key)
		}
	default:
		return fmt.Errorf("setting %q has unknown type %q", decl.Key, decl.Type)
	}
	return nil
}

// AppSettingStatus is one declared setting and whether it has a value. It never carries the
// value, so a status listing cannot leak a secret.
type AppSettingStatus struct {
	Decl AppSettingDecl
	Set  bool
}

// AppSettingStatuses reports set or unset for every declared setting, in declaration order.
func AppSettingStatuses(ctx context.Context, store *db.Store, decls []AppSettingDecl) ([]AppSettingStatus, error) {
	out := make([]AppSettingStatus, 0, len(decls))
	for _, d := range decls {
		set, err := db.AppSettingIsSet(ctx, store, AppSettingPrefix+d.Key)
		if err != nil {
			return nil, fmt.Errorf("read setting %q: %w", d.Key, err)
		}
		out = append(out, AppSettingStatus{Decl: d, Set: set})
	}
	return out, nil
}

// ErrUndeclaredFeature means no installed manifest declares a setting for the feature. A skill or
// job that requires such a feature must not run: the name may be a typo, or its app may not be
// installed.
var ErrUndeclaredFeature = errors.New("feature is not declared by any app setting")

// FeatureReady returns the keys of the feature's required settings that are still unset, in
// declaration order. An empty result means the feature may run. A feature that no declared
// setting names is an error (ErrUndeclaredFeature), so an unknown feature fails closed.
func FeatureReady(ctx context.Context, store *db.Store, decls []AppSettingDecl, feature string) ([]string, error) {
	statuses, err := AppSettingStatuses(ctx, store, decls)
	if err != nil {
		return nil, err
	}
	declared := false
	var missing []string
	for _, s := range statuses {
		if s.Decl.Feature != feature {
			continue
		}
		declared = true
		if !s.Set {
			missing = append(missing, s.Decl.Key)
		}
	}
	if !declared {
		return nil, fmt.Errorf("%w: %q", ErrUndeclaredFeature, feature)
	}
	return missing, nil
}

// AppSettingValue reads the value of one declared setting. A non-secret comes from
// runtime_settings. A secret is resolved through the keystore reference; a locked, nil or
// incomplete keystore is an error, never an empty value. set is false when nothing is stored.
// Callers must not log the returned value.
func AppSettingValue(ctx context.Context, store *db.Store, ks *keystore.Keystore, decl AppSettingDecl) (value string, set bool, err error) {
	var stored string
	err = db.NewRouteQueries(store).GetRuntimeSetting(ctx, AppSettingPrefix+decl.Key).Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read setting %q: %w", decl.Key, err)
	}
	if stored == "" {
		return "", false, nil
	}
	if decl.Type != SettingTypeSecret {
		return stored, true, nil
	}
	name, isRef := strings.CutPrefix(stored, keystoreRefPrefix)
	if !isRef {
		return "", false, fmt.Errorf("read setting %q: stored value is not a keystore reference", decl.Key)
	}
	if ks == nil || !ks.IsUnlocked() {
		return "", false, fmt.Errorf("read setting %q: the keystore is locked or unavailable", decl.Key)
	}
	secret, err := ks.Get(name)
	if err != nil {
		return "", false, fmt.Errorf("read setting %q: %w", decl.Key, err)
	}
	return secret, true, nil
}

// FeatureGate answers FeatureReady for one app's declarations. The daemon wires it into the skill
// inventory and the cron worker.
type FeatureGate struct {
	store *db.Store
	decls []AppSettingDecl
}

// NewFeatureGate binds a store to an app's declared settings.
func NewFeatureGate(store *db.Store, decls []AppSettingDecl) *FeatureGate {
	return &FeatureGate{store: store, decls: decls}
}

// FeatureReady lists the unset required keys of feature.
func (g *FeatureGate) FeatureReady(ctx context.Context, feature string) ([]string, error) {
	return FeatureReady(ctx, g.store, g.decls, feature)
}

// FeatureState is one declared feature and the keys of its required settings that are still
// unset. An empty Missing means the feature is ready.
type FeatureState struct {
	Feature string
	Missing []string
}

// Ready reports whether every required setting of the feature has a value.
func (f FeatureState) Ready() bool { return len(f.Missing) == 0 }

// FeatureStates reports every declared feature once, in the order its first setting is declared.
// It reads the store once for all features, so it agrees with FeatureReady for each of them.
func FeatureStates(ctx context.Context, store *db.Store, decls []AppSettingDecl) ([]FeatureState, error) {
	statuses, err := AppSettingStatuses(ctx, store, decls)
	if err != nil {
		return nil, err
	}
	index := map[string]int{}
	var out []FeatureState
	for _, s := range statuses {
		i, seen := index[s.Decl.Feature]
		if !seen {
			i = len(out)
			index[s.Decl.Feature] = i
			out = append(out, FeatureState{Feature: s.Decl.Feature})
		}
		if !s.Set {
			out[i].Missing = append(out[i].Missing, s.Decl.Key)
		}
	}
	return out, nil
}
