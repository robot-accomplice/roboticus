package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/rs/zerolog/log"

	"roboticus/internal/browser"
)

// captureActuationReceipt saves a screenshot of the page AFTER a successful stage-changing browser
// action (a navigation or a click, e.g. submitting an application) as a durable, human-viewable PNG
// under <workspace>/receipts. The tool_calls ledger records that the agent CLICKED submit or NAVIGATED
// to a site; a receipt proves the RESULT, so a reviewer can verify a stage actually happened once the
// agent has moved on and the live page is gone. Best-effort and non-fatal: it never fails the action and
// returns "" if nothing was saved (no browser, no workspace, or a capture/save error, all logged).
func captureActuationReceipt(ctx context.Context, tctx *Context, label string) string {
	if tctx == nil || tctx.Browser == nil || strings.TrimSpace(tctx.Workspace) == "" {
		return ""
	}
	shot := tctx.Browser.Execute(ctx, &browser.BrowserAction{Kind: browser.ActionScreenshot})
	if !shot.Success || len(shot.Data) == 0 {
		return ""
	}
	var env struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(shot.Data, &env); err != nil || env.Data == "" {
		return ""
	}
	png, err := base64.StdEncoding.DecodeString(env.Data)
	if err != nil {
		return ""
	}
	dir := filepath.Join(tctx.Workspace, "receipts")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Warn().Err(err).Msg("receipt: could not create receipts dir")
		return ""
	}
	name := fmt.Sprintf("receipt-%s-%s.png", time.Now().UTC().Format("20060102T150405.000"), sanitizeReceiptLabel(label))
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, png, 0o644); err != nil {
		log.Warn().Err(err).Msg("receipt: could not write screenshot")
		return ""
	}
	return path
}

// sanitizeReceiptLabel reduces an action label to a short, filename-safe token.
func sanitizeReceiptLabel(label string) string {
	label = strings.ToLower(strings.TrimSpace(label))
	var b strings.Builder
	for _, r := range label {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '_' || r == '/' || r == '.' || r == ':':
			b.WriteByte('-')
		}
		if b.Len() >= 48 {
			break
		}
	}
	if s := strings.Trim(b.String(), "-"); s != "" {
		return s
	}
	return "action"
}
