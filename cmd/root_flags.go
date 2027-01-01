package cmd

import (
	"os"
	"strings"

	"roboticus/internal/core"

	"github.com/spf13/viper"
)

// flagBinding ties a flag or an env variable to its viper key.
type flagBinding struct {
	source string // flag name or env variable
	key    string
}

// persistentFlagBindings is the one table of flag-to-key bindings. registerPersistentFlags
// binds them in viper, and processConfigOverrides reads the same table, so a new bound flag
// also survives every config hot reload (KOP-437).
var persistentFlagBindings = []flagBinding{
	{"port", "server.port"},
	{"bind", "server.bind"},
	{"url", "gateway.url"},
	{"config", "config"},
	{"api-key", "server.api_key"},
	{"profile", "profile"},
	{"color", "color"},
	{"quiet", "quiet"},
	{"json", "json"},
}

// envBindings maps viper keys to env variables that do not follow the ROBOTICUS_<KEY> pattern.
var envBindings = []flagBinding{
	{"ROBOTICUS_CONFIG", "config"},
	{"ROBOTICUS_API_KEY", "server.api_key"},
}

// registerPersistentFlags declares the flags every command inherits and binds them to
// their viper keys and environment variables.
func registerPersistentFlags() {
	rootCmd.PersistentFlags().StringVarP(&cfgFile, "config", "c", "", "config file (default ~/.roboticus/roboticus.toml)")
	rootCmd.PersistentFlags().Int("port", core.DefaultServerPort, "server port")
	rootCmd.PersistentFlags().String("bind", core.DefaultServerBind, "server bind address")
	rootCmd.PersistentFlags().String("url", "", "gateway URL for management commands (env: ROBOTICUS_URL)")
	rootCmd.PersistentFlags().String("api-key", "", "server.api_key to present to a running daemon (env: ROBOTICUS_API_KEY)")
	rootCmd.PersistentFlags().String("profile", "", "profile name for state isolation (env: ROBOTICUS_PROFILE)")
	rootCmd.PersistentFlags().String("color", "auto", "color output: auto, always, never")
	rootCmd.PersistentFlags().String("theme", "crt-green", "color theme (env: ROBOTICUS_THEME)")
	rootCmd.PersistentFlags().Bool("no-draw", false, "disable CRT typewriter draw effect")
	rootCmd.PersistentFlags().Bool("nerdmode", false, "retro mode (env: ROBOTICUS_NERDMODE)")
	rootCmd.PersistentFlags().Bool("quiet", false, "suppress informational output")
	rootCmd.PersistentFlags().Bool("json", false, "output structured JSON")
	rootCmd.PersistentFlags().Bool("allow-newer-schema", false, "allow opening a database with a newer schema_version than this binary (env: ROBOTICUS_ALLOW_NEWER_SCHEMA)")

	for _, b := range persistentFlagBindings {
		_ = viper.BindPFlag(b.key, rootCmd.PersistentFlags().Lookup(b.source))
	}
	for _, b := range envBindings {
		_ = viper.BindEnv(b.key, b.source)
	}
}

// processConfigOverrides returns the config keys this process sets from its environment
// and its command line, with the precedence viper uses: a changed flag beats an env
// variable, and an env variable beats the file. Env lookup matches viper.AutomaticEnv
// with the ROBOTICUS prefix and no key replacer: key "a.b" reads ROBOTICUS_A.B.
func processConfigOverrides() map[string]string {
	overrides := map[string]string{}
	for _, key := range viper.AllKeys() {
		if v, ok := os.LookupEnv("ROBOTICUS_" + strings.ToUpper(key)); ok {
			overrides[key] = v
		}
	}
	for _, b := range envBindings {
		if v, ok := os.LookupEnv(b.source); ok {
			overrides[b.key] = v
		}
	}
	for _, b := range persistentFlagBindings {
		if f := rootCmd.PersistentFlags().Lookup(b.source); f != nil && f.Changed {
			overrides[b.key] = f.Value.String()
		}
	}
	return overrides
}
