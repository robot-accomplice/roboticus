// Code organization: part of package browser, split from browser.go (~500-line cap).
package browser

import (
	"context"
	"encoding/json"
	"fmt"
)

func (b *Browser) cdpURL(path string) string {
	return fmt.Sprintf("http://127.0.0.1:%d%s", b.cfg.CDPPort, path)
}

func (b *Browser) cdpNavigate(ctx context.Context, url string) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionNavigate, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Page.navigate", map[string]string{"url": url})
	if err != nil {
		return ActionResult{Action: ActionNavigate, Error: err.Error()}
	}
	return ActionResult{Action: ActionNavigate, Success: true, Data: result}
}

func (b *Browser) cdpEvaluate(ctx context.Context, script string) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionEvaluate, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		"expression":    script,
		"returnByValue": true,
	})
	if err != nil {
		return ActionResult{Action: ActionEvaluate, Error: err.Error()}
	}
	return ActionResult{Action: ActionEvaluate, Success: true, Data: result}
}

func (b *Browser) cdpScreenshot(ctx context.Context) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionScreenshot, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Page.captureScreenshot", map[string]string{"format": "png"})
	if err != nil {
		return ActionResult{Action: ActionScreenshot, Error: err.Error()}
	}
	return ActionResult{Action: ActionScreenshot, Success: true, Data: result}
}

func (b *Browser) cdpReadPage(ctx context.Context) ActionResult {
	return b.cdpEvaluate(ctx, `({url: document.URL, title: document.title, text: document.body.innerText, htmlLength: document.documentElement.outerHTML.length})`)
}

func (b *Browser) cdpGetCookies(ctx context.Context) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionGetCookies, Error: "no CDP session"}
	}
	result, err := b.session.SendCommand(ctx, "Network.getCookies", nil)
	if err != nil {
		return ActionResult{Action: ActionGetCookies, Error: err.Error()}
	}
	return ActionResult{Action: ActionGetCookies, Success: true, Data: result}
}

func (b *Browser) cdpSimpleCommand(ctx context.Context, method string, kind ActionKind) ActionResult {
	if b.session == nil {
		return ActionResult{Action: kind, Error: "no CDP session"}
	}
	_, err := b.session.SendCommand(ctx, method, nil)
	if err != nil {
		return ActionResult{Action: kind, Error: err.Error()}
	}
	return ActionResult{Action: kind, Success: true}
}

// ListTargets returns all CDP targets (tabs).
func (b *Browser) ListTargets() ([]PageInfo, error) {
	resp, err := b.httpGet(b.cdpURL("/json/list"))
	if err != nil {
		return nil, fmt.Errorf("browser: list targets: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	var targets []struct {
		ID    string `json:"id"`
		URL   string `json:"url"`
		Title string `json:"title"`
		Type  string `json:"type"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&targets); err != nil {
		return nil, err
	}

	var pages []PageInfo
	for _, t := range targets {
		if t.Type == "page" {
			pages = append(pages, PageInfo{ID: t.ID, URL: t.URL, Title: t.Title})
		}
	}
	return pages, nil
}
