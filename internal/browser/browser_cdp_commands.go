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

// cdpSetFileInput sets files on a file <input> matched by selector. It resolves the element to a
// live objectId (Runtime.evaluate) and hands it to DOM.setFileInputFiles — a privileged CDP op
// that page JavaScript cannot perform (browsers block setting input.files), which is exactly why a
// dedicated tool is needed for résumé/document uploads that would otherwise require a native dialog.
func (b *Browser) cdpSetFileInput(ctx context.Context, selector string, files []string) ActionResult {
	if b.session == nil {
		return ActionResult{Action: ActionSetFileInput, Error: "no CDP session"}
	}
	evalRes, err := b.session.SendCommand(ctx, "Runtime.evaluate", map[string]any{
		"expression":    fmt.Sprintf("document.querySelector(%q)", selector),
		"returnByValue": false,
	})
	if err != nil {
		return ActionResult{Action: ActionSetFileInput, Error: err.Error()}
	}
	var ev struct {
		Result struct {
			ObjectID string `json:"objectId"`
		} `json:"result"`
	}
	if e := json.Unmarshal(evalRes, &ev); e != nil || ev.Result.ObjectID == "" {
		return ActionResult{Action: ActionSetFileInput, Error: "file input element not found for selector: " + selector}
	}
	if _, err := b.session.SendCommand(ctx, "DOM.setFileInputFiles", map[string]any{
		"files":    files,
		"objectId": ev.Result.ObjectID,
	}); err != nil {
		return ActionResult{Action: ActionSetFileInput, Error: err.Error()}
	}
	return ActionResult{Action: ActionSetFileInput, Success: true}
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
