package models

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/llm"
)

// modelsProvisionEmbedderCmd pulls the local embedding model so behavioral
// correction runs at semantic strength instead of the n-gram floor. It is the
// opt-in counterpart to the daemon's boot-time reachability probe: the daemon
// reports and runs on the fallback when the model is missing; this command
// fixes that on demand without auto-pulling at boot.
var modelsProvisionEmbedderCmd = &cobra.Command{
	Use:   "provision-embedder",
	Short: "Pull the local embedding model so behavioral correction runs at semantic strength",
	Long: "Resolves the configured local embedding provider (Ollama by default) and ensures " +
		"its embedding model is pulled. Behavioral-correction guards run at \"semantic\" strength " +
		"only when a local embedder is reachable with its model present; otherwise they fall back " +
		"to the deterministic n-gram floor. Cloud embedders need no pull and are rejected here.",
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		cfg, err := cmdutil.LoadConfig()
		if err != nil {
			return err
		}
		name := llm.SelectEmbeddingProvider(&cfg)
		if name == "" {
			return fmt.Errorf("no embedding provider configured; set memory.embedding_provider or add a provider with an embedding model")
		}
		pc, ok := cfg.Providers[name]
		if !ok {
			return fmt.Errorf("embedding provider %q is not defined in config", name)
		}
		if !pc.IsLocal {
			return fmt.Errorf("embedding provider %q is not local; provisioning only applies to a local Ollama embedder (cloud embedders need no pull)", name)
		}
		model := strings.TrimSpace(pc.EmbeddingModel)
		if model == "" {
			return fmt.Errorf("embedding provider %q has no embedding_model configured", name)
		}
		baseURL := strings.TrimRight(pc.URL, "/")
		_ = printBenchmarkField(os.Stdout, "Provider", fmt.Sprintf("%s (%s)", name, baseURL))
		_ = printBenchmarkField(os.Stdout, "Model", model)

		ctx := cmd.Context()
		if hasOllamaModel(ctx, &http.Client{Timeout: 5 * time.Second}, baseURL, model) {
			_ = printBenchmarkField(os.Stdout, "Status", "already provisioned")
			return nil
		}
		_ = printBenchmarkField(os.Stdout, "Status", "pulling… (this may take a few minutes)")
		if err := pullOllamaModel(ctx, baseURL, model); err != nil {
			return fmt.Errorf("pull %s: %w", model, err)
		}
		if !hasOllamaModel(ctx, &http.Client{Timeout: 5 * time.Second}, baseURL, model) {
			return fmt.Errorf("pull reported complete but %s is still not listed by %s/api/tags", model, baseURL)
		}
		_ = printBenchmarkField(os.Stdout, "Status", "provisioned")
		return nil
	},
}

// hasOllamaModel reports whether the model is already pulled, per /api/tags.
func hasOllamaModel(ctx context.Context, client *http.Client, baseURL, model string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/api/tags", nil)
	if err != nil {
		return false
	}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return false
	}
	var data struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model"`
		} `json:"models"`
	}
	if json.NewDecoder(resp.Body).Decode(&data) != nil {
		return false
	}
	for _, m := range data.Models {
		if embedModelMatches(m.Name, model) || embedModelMatches(m.Model, model) {
			return true
		}
	}
	return false
}

// embedModelMatches treats "nomic-embed-text" and "nomic-embed-text:latest" as
// the same model, since Ollama appends a ":<tag>" the config usually omits.
func embedModelMatches(tag, want string) bool {
	tag = strings.TrimSpace(tag)
	return tag == want || strings.HasPrefix(tag, want+":")
}

// pullOllamaModel streams POST /api/pull and reports status transitions. No
// client timeout is set because a pull can take minutes; cancellation rides on
// ctx instead.
func pullOllamaModel(ctx context.Context, baseURL, model string) error {
	body, _ := json.Marshal(map[string]any{"name": model})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/pull", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{}).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama pull returned status %d", resp.StatusCode)
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	lastStatus := ""
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Status string `json:"status"`
			Error  string `json:"error"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}
		if ev.Error != "" {
			return fmt.Errorf("%s", ev.Error)
		}
		if ev.Status != "" && ev.Status != lastStatus {
			lastStatus = ev.Status
			_ = printBenchmarkField(os.Stdout, "Pull", ev.Status)
		}
	}
	return scanner.Err()
}
