package browser

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"roboticus/internal/proc"
)

const defaultCarbonylBinary = "carbonyl"

var ansiControlPattern = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\a]*(?:\a|\x1b\\)|P[^\x1b]*(?:\x1b\\))`)

type CarbonylConfig struct {
	BinaryPath     string
	ExtraArgs      []string
	TimeoutSeconds int
	// Sandbox confines the carbonyl child (and its chromium grandchildren)
	// before it starts. Nil leaves it unconfined (sandboxing disabled). Sourced
	// from core.Config.SandboxApplier via BrowserConfig.
	Sandbox func(*exec.Cmd)
}

type CarbonylBackend struct {
	cfg        CarbonylConfig
	available  bool
	mu         sync.Mutex
	currentURL string
	lastPage   PageContent
}

func NewCarbonylBackend(cfg CarbonylConfig) *CarbonylBackend {
	if strings.TrimSpace(cfg.BinaryPath) == "" {
		cfg.BinaryPath = defaultCarbonylBinary
	}
	if cfg.TimeoutSeconds <= 0 {
		cfg.TimeoutSeconds = DefaultTimeoutSeconds
	}
	_, err := exec.LookPath(cfg.BinaryPath)
	return &CarbonylBackend{cfg: cfg, available: err == nil}
}

func (b *CarbonylBackend) Execute(ctx context.Context, action *BrowserAction) ActionResult {
	if action == nil {
		return ActionResult{Error: "browser action is required"}
	}
	if !b.available {
		return ActionResult{Action: action.Kind, Error: "carbonyl executable not available"}
	}
	switch action.Kind {
	case ActionNavigate:
		return b.navigate(ctx, action.URL)
	case ActionReadPage:
		return b.readPage(ctx)
	case ActionReload:
		return b.reload(ctx)
	default:
		return ActionResult{
			Action: action.Kind,
			Error:  fmt.Sprintf("carbonyl backend does not support %s through the shared action contract", action.Kind),
		}
	}
}

func (b *CarbonylBackend) Name() string { return BackendCarbonyl }

func (b *CarbonylBackend) IsAvailable() bool { return b.available }

func (b *CarbonylBackend) navigate(ctx context.Context, rawURL string) ActionResult {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return ActionResult{Action: ActionNavigate, Error: "url is required"}
	}
	page, err := b.render(ctx, rawURL)
	if err != nil {
		return ActionResult{Action: ActionNavigate, Error: err.Error()}
	}
	b.mu.Lock()
	b.currentURL = rawURL
	b.lastPage = page
	b.mu.Unlock()
	data, _ := json.Marshal(page)
	return ActionResult{Action: ActionNavigate, Success: true, Data: data}
}

func (b *CarbonylBackend) readPage(ctx context.Context) ActionResult {
	b.mu.Lock()
	page := b.lastPage
	currentURL := b.currentURL
	b.mu.Unlock()
	if page.URL == "" && currentURL == "" {
		return ActionResult{Action: ActionReadPage, Error: "no page has been loaded"}
	}
	if page.URL == "" {
		var err error
		page, err = b.render(ctx, currentURL)
		if err != nil {
			return ActionResult{Action: ActionReadPage, Error: err.Error()}
		}
	}
	data, _ := json.Marshal(page)
	return ActionResult{Action: ActionReadPage, Success: true, Data: data}
}

func (b *CarbonylBackend) reload(ctx context.Context) ActionResult {
	b.mu.Lock()
	currentURL := b.currentURL
	b.mu.Unlock()
	if currentURL == "" {
		return ActionResult{Action: ActionReload, Error: "no page has been loaded"}
	}
	return b.navigate(ctx, currentURL)
}

func (b *CarbonylBackend) render(ctx context.Context, rawURL string) (PageContent, error) {
	timeout := time.Duration(b.cfg.TimeoutSeconds) * time.Second
	args := append([]string{}, b.cfg.ExtraArgs...)
	args = append(args, rawURL)
	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var out bytes.Buffer
	// One-shot render via the shared process seam: combined stdout+stderr into
	// out, process-group kill so carbonyl's chromium grandchildren are reaped,
	// and lifetime bound to execCtx (timeout -> group kill). Done() fires once
	// the child is reaped, by which point cmd.Wait has flushed out.
	p, err := proc.Start(execCtx, proc.Options{
		Command:        b.cfg.BinaryPath,
		Args:           args,
		CombinedOutput: &out,
		ProcessGroup:   true,
		Sandbox:        b.cfg.Sandbox,
	})
	if err != nil {
		return PageContent{}, fmt.Errorf("carbonyl execution failed: %w", err)
	}
	<-p.Done()
	runErr := p.ExitErr()
	rendered := strings.TrimSpace(stripTerminalControls(out.String()))
	if runErr != nil && execCtx.Err() == nil {
		return PageContent{}, fmt.Errorf("carbonyl execution failed: %w: %s", runErr, strings.TrimSpace(stripTerminalControls(out.String())))
	}
	if execCtx.Err() != nil && rendered == "" {
		return PageContent{}, fmt.Errorf("carbonyl execution timed out after %s", timeout)
	}
	text := normalizeRenderedText(rendered)
	return PageContent{
		URL:        rawURL,
		Title:      inferRenderedTitle(text),
		Text:       text,
		HTMLLength: 0,
	}, nil
}

func stripTerminalControls(value string) string {
	return ansiControlPattern.ReplaceAllString(value, "")
}

func normalizeRenderedText(value string) string {
	lines := strings.Split(value, "\n")
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSpace(strings.ReplaceAll(line, "\r", ""))
		line = strings.Trim(line, "▄ ")
		if line != "" {
			cleaned = append(cleaned, line)
		}
	}
	return strings.Join(cleaned, "\n")
}

func inferRenderedTitle(text string) string {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}
