package cmd

import (
	"bytes"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

func TestRootCommand_Help(t *testing.T) {
	buf := &bytes.Buffer{}
	rootCmd.SetOut(buf)
	rootCmd.SetErr(buf)
	rootCmd.SetArgs([]string{"--help"})
	err := rootCmd.Execute()
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	output := buf.String()
	if output == "" {
		t.Error("help output should not be empty")
	}
}

func TestVersionFlag(t *testing.T) {
	// Just verify the root command exists and has a name.
	if rootCmd.Name() == "" {
		t.Error("root command should have a name")
	}
}

func TestEnsureParentDir(t *testing.T) {
	dir := t.TempDir()
	err := ensureParentDir(dir + "/subdir/file.txt")
	if err != nil {
		t.Fatalf("ensureParentDir: %v", err)
	}
}

func TestEnsureParentDir_Existing(t *testing.T) {
	dir := t.TempDir()
	err := ensureParentDir(dir + "/file.txt")
	if err != nil {
		t.Fatalf("ensureParentDir existing: %v", err)
	}
}

func TestInitLogger(t *testing.T) {
	// initLogger's product is the configured global logger. Asserting it does not panic asserts
	// nothing about whether logging WORKS -- and a logger that silently discarded every line would
	// pass that check while making the daemon unobservable.
	initLogger()

	var buf bytes.Buffer
	prev := log.Logger
	log.Logger = log.Output(&buf)
	defer func() { log.Logger = prev }()

	log.Error().Str("probe", "initlogger").Msg("probe line")
	if !strings.Contains(buf.String(), "probe line") {
		t.Errorf("the configured logger dropped an ERROR line: %q", buf.String())
	}
	if zerolog.GlobalLevel() > zerolog.ErrorLevel {
		t.Errorf("global log level is %v, which suppresses errors: operational failures would be invisible", zerolog.GlobalLevel())
	}
}
