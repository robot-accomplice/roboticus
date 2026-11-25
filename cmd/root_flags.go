package cmd

import (
	"kopos/internal/core"

	"github.com/spf13/viper"
)

// registerPersistentFlags declares the flags every command inherits and binds them to
// their viper keys and environment variables.
func registerPersistentFlags() {
	rootCmd.PersistentFlags().StringVarP(&cfgFile, "config", "c", "", "config file (default ~/.kopos/kopos.toml)")
	rootCmd.PersistentFlags().Int("port", core.DefaultServerPort, "server port")
	rootCmd.PersistentFlags().String("bind", core.DefaultServerBind, "server bind address")
	rootCmd.PersistentFlags().String("url", "", "gateway URL for management commands (env: KOPOS_URL)")
	rootCmd.PersistentFlags().String("api-key", "", "server.api_key to present to a running daemon (env: KOPOS_API_KEY)")
	rootCmd.PersistentFlags().String("profile", "", "profile name for state isolation (env: KOPOS_PROFILE)")
	rootCmd.PersistentFlags().String("color", "auto", "color output: auto, always, never")
	rootCmd.PersistentFlags().String("theme", "crt-green", "color theme (env: KOPOS_THEME)")
	rootCmd.PersistentFlags().Bool("no-draw", false, "disable CRT typewriter draw effect")
	rootCmd.PersistentFlags().Bool("nerdmode", false, "retro mode (env: KOPOS_NERDMODE)")
	rootCmd.PersistentFlags().Bool("quiet", false, "suppress informational output")
	rootCmd.PersistentFlags().Bool("json", false, "output structured JSON")

	_ = viper.BindPFlag("server.port", rootCmd.PersistentFlags().Lookup("port"))
	_ = viper.BindPFlag("server.bind", rootCmd.PersistentFlags().Lookup("bind"))
	_ = viper.BindPFlag("gateway.url", rootCmd.PersistentFlags().Lookup("url"))
	_ = viper.BindPFlag("config", rootCmd.PersistentFlags().Lookup("config"))
	_ = viper.BindPFlag("server.api_key", rootCmd.PersistentFlags().Lookup("api-key"))
	_ = viper.BindPFlag("profile", rootCmd.PersistentFlags().Lookup("profile"))
	_ = viper.BindPFlag("color", rootCmd.PersistentFlags().Lookup("color"))
	_ = viper.BindPFlag("quiet", rootCmd.PersistentFlags().Lookup("quiet"))
	_ = viper.BindPFlag("json", rootCmd.PersistentFlags().Lookup("json"))
	_ = viper.BindEnv("config", "KOPOS_CONFIG")
	_ = viper.BindEnv("server.api_key", "KOPOS_API_KEY")
}
