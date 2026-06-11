package tuicmd

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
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
		if visible := pipeline.UserVisibleFailureMessage(err); strings.TrimSpace(visible) != "" {
			return tui.RunnerResponse{Role: "framework", Content: visible}, nil
		}
		return tui.RunnerResponse{}, err
	}
	return tui.RunnerResponse{Role: "assistant", Content: outcome.Content}, nil
}
