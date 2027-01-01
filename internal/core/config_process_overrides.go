package core

import (
	"errors"
	"fmt"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/rs/zerolog/log"
)

// Process config overrides (KOP-437).
//
// The CLI root reads env variables and command-line flags (ROBOTICUS_API_KEY, --port, --bind,
// and any ROBOTICUS_<KEY> viper resolves) on top of the config file. Those values are facts of
// the running process, not of the file. The boot path used to apply them through viper only,
// so the first hot reload re-parsed the file alone and dropped them.
//
// The root now records them once here, and ParseFileForLifecycle -- the one parse every
// boot, reload and post-write notify goes through -- applies them after the file and the
// provider merges. The plain file loaders (LoadConfigFromFile, ParseFile) never apply them:
// read-modify-write callers write their result back to disk, and an env-only secret must
// never reach the file.
var (
	processOverridesMu sync.RWMutex
	processOverrides   map[string]string
)

// SetProcessConfigOverrides records the env and flag overrides of this process, as dotted
// config keys (the toml tag path, for example "server.port") mapped to their raw string
// values. Pass nil to clear (tests). The CLI root calls it once, after it resolves the
// config file.
func SetProcessConfigOverrides(overrides map[string]string) {
	copied := make(map[string]string, len(overrides))
	for k, v := range overrides {
		copied[strings.ToLower(k)] = v
	}
	processOverridesMu.Lock()
	processOverrides = copied
	processOverridesMu.Unlock()
}

// applyProcessOverrides writes every recorded override into cfg. A key that names no config
// field is logged and skipped: viper also resolves non-config keys (profile, color) from the
// environment. A value that does not parse for its field is an error, because silently
// keeping the file value would leave the operator believing the override applied.
func applyProcessOverrides(cfg *Config) error {
	processOverridesMu.RLock()
	keys := make([]string, 0, len(processOverrides))
	for k := range processOverrides {
		keys = append(keys, k)
	}
	values := processOverrides
	processOverridesMu.RUnlock()

	sort.Strings(keys) // deterministic order, so a failure names the same key every time
	for _, key := range keys {
		err := setConfigPath(reflect.ValueOf(cfg).Elem(), strings.Split(key, "."), values[key])
		if errors.Is(err, errNoConfigField) {
			log.Debug().Str("key", key).Msg("config: process override names no config field; skipped")
			continue
		}
		if err != nil {
			return fmt.Errorf("apply process override %s: %w", key, err)
		}
	}
	return nil
}

var errNoConfigField = errors.New("no config field")

// setConfigPath walks v by toml tag (case-insensitive: viper lowercases keys) and sets the
// leaf named by path to raw.
func setConfigPath(v reflect.Value, path []string, raw string) error {
	if v.Kind() == reflect.Pointer {
		if v.IsNil() {
			v.Set(reflect.New(v.Type().Elem()))
		}
		v = v.Elem()
	}
	if len(path) == 0 {
		return setConfigLeaf(v, raw)
	}
	switch v.Kind() {
	case reflect.Struct:
		field, ok := fieldByTOMLTag(v, path[0])
		if !ok {
			return errNoConfigField
		}
		return setConfigPath(field, path[1:], raw)
	case reflect.Map:
		if v.Type().Key().Kind() != reflect.String {
			return errNoConfigField
		}
		if v.IsNil() {
			v.Set(reflect.MakeMap(v.Type()))
		}
		// Map entries are not addressable: copy the entry out, set the field, put it back,
		// so the entry's other fields keep their values.
		mapKey := reflect.ValueOf(path[0]).Convert(v.Type().Key())
		entry := reflect.New(v.Type().Elem()).Elem()
		if existing := v.MapIndex(mapKey); existing.IsValid() {
			entry.Set(existing)
		}
		if err := setConfigPath(entry, path[1:], raw); err != nil {
			return err
		}
		v.SetMapIndex(mapKey, entry)
		return nil
	default:
		return errNoConfigField
	}
}

func fieldByTOMLTag(v reflect.Value, name string) (reflect.Value, bool) {
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag, _, _ := strings.Cut(f.Tag.Get("toml"), ",")
		if tag == "-" {
			continue
		}
		if strings.EqualFold(tag, name) {
			return v.Field(i), true
		}
	}
	return reflect.Value{}, false
}

func setConfigLeaf(v reflect.Value, raw string) error {
	switch v.Kind() {
	case reflect.String:
		v.SetString(raw)
	case reflect.Bool:
		b, err := strconv.ParseBool(strings.TrimSpace(raw))
		if err != nil {
			return err
		}
		v.SetBool(b)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetInt(n)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n, err := strconv.ParseUint(strings.TrimSpace(raw), 10, v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetUint(n)
	case reflect.Float32, reflect.Float64:
		f, err := strconv.ParseFloat(strings.TrimSpace(raw), v.Type().Bits())
		if err != nil {
			return err
		}
		v.SetFloat(f)
	case reflect.Slice:
		if v.Type().Elem().Kind() != reflect.String {
			return fmt.Errorf("unsupported override type %s", v.Type())
		}
		// Comma-separated, as viper's string-to-slice hook reads an env list.
		parts := strings.Split(raw, ",")
		out := reflect.MakeSlice(v.Type(), 0, len(parts))
		for _, p := range parts {
			if p = strings.TrimSpace(p); p != "" {
				out = reflect.Append(out, reflect.ValueOf(p).Convert(v.Type().Elem()))
			}
		}
		v.Set(out)
	default:
		return fmt.Errorf("unsupported override type %s", v.Type())
	}
	return nil
}
