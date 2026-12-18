package admin

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	"kopos/cmd/internal/cmdutil"
)

func newServiceInFlightCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "inflight",
		Short: "Show turns currently in flight on the running daemon",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := cmdutil.LoadConfig()
			if err != nil {
				return err
			}
			host := cfg.Server.Bind
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			port := cfg.Server.Port
			if port <= 0 {
				port = 18789
			}
			endpoint := fmt.Sprintf("http://%s:%d/api/runtime/inflight", host, port)
			req, err := http.NewRequestWithContext(cmd.Context(), http.MethodGet, endpoint, nil)
			if err != nil {
				return err
			}
			if cfg.Server.APIKey != "" {
				req.Header.Set("x-api-key", cfg.Server.APIKey)
			}
			client := &http.Client{Timeout: 5 * time.Second}
			resp, err := client.Do(req)
			if err != nil {
				return fmt.Errorf("query running daemon at %s: %w", endpoint, err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK {
				body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
				return fmt.Errorf("daemon returned HTTP %d: %s", resp.StatusCode, string(body))
			}
			var payload struct {
				Count int `json:"count"`
				Turns []struct {
					TurnID    string `json:"turn_id"`
					SessionID string `json:"session_id"`
					State     string `json:"state"`
					ElapsedMs int64  `json:"elapsed_ms"`
				} `json:"turns"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
				return fmt.Errorf("decode inflight response: %w", err)
			}
			cmdutil.PrintSection("Daemon · in-flight turns")
			if payload.Count == 0 {
				cmdutil.PrintOK("No in-flight turns (safe to restart).")
				return nil
			}
			cmdutil.PrintNote("%d turn(s) currently in flight:", payload.Count)
			for _, t := range payload.Turns {
				cmdutil.PrintStep("turn=%s session=%s state=%s elapsed=%dms", t.TurnID, t.SessionID, t.State, t.ElapsedMs)
			}
			return nil
		},
	}
}
