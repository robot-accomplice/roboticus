package tuicmd

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/daemon"
	"roboticus/internal/db"
	"roboticus/internal/pipeline"
	"roboticus/internal/tui"
)

var tuiCmd = &cobra.Command{
	Use:   "tui",
	Short: "Launch interactive terminal interface",
	RunE: func(cmd *cobra.Command, args []string) error {
		runner, closeRunner, err := newLocalRunner(cmd)
		if err != nil {
			return err
		}
		defer closeRunner()
		model := tui.NewModelWithRunner(runner)
		_, err = tea.NewProgram(model).Run()
		return err
	},
}

type localRunner struct {
	agentID   string
	agentName string
	store     *db.Store
	runtime   *daemon.LocalPipelineRuntime
}

func newLocalRunner(cmd *cobra.Command) (*localRunner, func(), error) {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return nil, func() {}, err
	}
	if cfg.Database.Path != ":memory:" {
		if err := cmdutil.EnsureParentDir(cfg.Database.Path); err != nil {
			return nil, func() {}, err
		}
	}
	store, err := db.Open(cfg.Database.Path)
	if err != nil {
		return nil, func() {}, err
	}
	runtime, err := daemon.NewLocalPipelineRuntime(cmd.Context(), &cfg, store)
	if err != nil {
		_ = store.Close()
		return nil, func() {}, err
	}
	agentID := strings.TrimSpace(cfg.Agent.ID)
	if agentID == "" {
		agentID = "default"
	}
	agentName := strings.TrimSpace(cfg.Agent.Name)
	if agentName == "" {
		agentName = "Roboticus"
	}
	closeRunner := func() {
		runtime.Close()
		_ = store.Close()
	}
	return &localRunner{
		agentID:   agentID,
		agentName: agentName,
		store:     store,
		runtime:   runtime,
	}, closeRunner, nil
}

func (r *localRunner) CreateSession(ctx context.Context) (string, error) {
	scope := "tui:" + time.Now().UTC().Format("20060102T150405.000000000")
	sess, err := r.store.FindOrCreateSession(ctx, r.agentID, scope)
	if err != nil {
		return "", err
	}
	return sess.ID, nil
}

func (r *localRunner) SendMessage(ctx context.Context, sessionID, content string) (tui.RunnerResponse, error) {
	outcome, err := pipeline.RunPipeline(ctx, r.runtime.Pipeline, pipeline.PresetTUI(), pipeline.Input{
		Content:   content,
		SessionID: sessionID,
		AgentID:   r.agentID,
		AgentName: r.agentName,
		Platform:  "tui",
		SenderID:  "local-tui",
		ChatID:    "local-tui",
	})
	if err != nil {
		// The raw detail already went to the log sink inside the pipeline; log
		// it once more here for RCA, then hand back a clean framework message.
		log.Error().Err(err).Msg("tui pipeline turn failed")
		return presentRunnerError(err), nil
	}
	return tui.RunnerResponse{Role: "assistant", Content: outcome.Content}, nil
}

// presentRunnerError converts a terminal pipeline failure (including the
// unconfigured-model case) into a clean, honest framework message. The TUI owns
// the terminal, so a raw error/transport dump must never reach it as an error —
// it would render into the viewport. This is the single, total seam for
// pipeline errors entering the TUI: it always returns a non-empty framework
// response and never surfaces err.Error() verbatim. UserVisibleFailureMessage
// already yields a non-empty string for any non-nil error; the guard is a
// belt-and-braces floor so this seam can never emit an empty turn.
func presentRunnerError(err error) tui.RunnerResponse {
	visible := strings.TrimSpace(pipeline.UserVisibleFailureMessage(err))
	if visible == "" {
		visible = "Something went wrong and we couldn't complete this request."
	}
	return tui.RunnerResponse{Role: "framework", Content: visible}
}
