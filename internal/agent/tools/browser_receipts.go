package tools

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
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
	dir := filepath.Join(tctx.Workspace, ReceiptsDirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		log.Warn().Err(err).Msg("receipt: could not create receipts dir")
		return ""
	}
	name := fmt.Sprintf("receipt-%s-%s.png", time.Now().UTC().Format("20060102T150405.000"), sanitizeReceiptLabel(label))
	path := filepath.Join(dir, name)
	// 0600, not 0644: a receipt is a full-viewport screenshot taken AFTER an identity_ref fill, so by
	// construction it renders the operator's real name, address and phone. Nothing else on the host
	// needs to read it.
	if err := os.WriteFile(path, png, 0o600); err != nil {
		log.Warn().Err(err).Msg("receipt: could not write screenshot")
		return ""
	}
	pruneReceipts(dir, tctx.ReceiptRetentionMaxCount)
	return path
}

// Receipts are full-viewport lossless PNGs. Measured on a real box: 142 KB mean, and 9.7 MB/day
// while merely EXERCISING the browser -- and nothing reclaims them. No retention path covers
// <workspace>/receipts: the age-bounded prune is SQL-table only, the mechanic's disk domain owns
// backup/undo, and its workspace domain is root-only, non-recursive by design. So the directory has
// been growing without bound on the operator's machine.
//
// Bounding it HERE rather than in a sweep elsewhere keeps the policy with the only code that writes
// the directory; a separate sweep is a second place to forget. Count-bounded rather than age-bounded
// because the value of a receipt is positional (the last N actuations are what an RCA replays), and
// a count bound is the one that cannot be defeated by a burst.
//
// DefaultReceiptRetentionMaxCount is the fallback when BrowserConfig.ReceiptRetentionMaxCount is 0
// (unset). It is the DEFAULT, not the only value: an operator whose audit needs exceed it raises the
// config, and a negative config disables pruning entirely.
const DefaultReceiptRetentionMaxCount = 300 // ~43 MB at the measured mean

// pruneReceipts keeps the newest `max` receipts and removes the rest. max <= 0 from the caller means
// "unbounded" (config disabled pruning); 0 resolves to the default before this is called. Best-effort:
// this must never fail an actuation. RCA-2 / fail-loud: an actuation receipt is the durable proof of
// an autonomous real-world action, so reclaiming one is NOT a silent debug detail -- it shrinks the
// audit window. Report at Info with the retention bound and the timestamp of the OLDEST kept receipt,
// so an operator can see how far back the evidence now reaches.
func pruneReceipts(dir string, maxLen int) {
	if maxLen == 0 {
		maxLen = DefaultReceiptRetentionMaxCount
	}
	if maxLen < 0 {
		return // pruning disabled: operator opted to keep every receipt
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	type aged struct {
		path string
		mod  time.Time
	}
	var files []aged
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".png") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, aged{filepath.Join(dir, e.Name()), info.ModTime()})
	}
	if len(files) <= maxLen {
		return
	}
	sort.Slice(files, func(i, j int) bool { return files[i].mod.After(files[j].mod) })
	var removed int
	for _, f := range files[maxLen:] {
		if err := os.Remove(f.path); err == nil {
			removed++
		}
	}
	if removed > 0 {
		oldestKept := files[maxLen-1].mod
		log.Info().Int("removed", removed).Int("kept", maxLen).Time("oldest_kept", oldestKept).
			Msg("receipt: pruned oldest actuation receipts to the retention bound; audit evidence older than oldest_kept is no longer on disk")
	}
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

// ReceiptsDirName is the workspace subdirectory holding actuation receipts. Named so the
// file-upload guard can refuse it: receipts are screenshots of FILLED forms, so the framework
// writes the operator's PII into the very sandbox that browser_set_file_input is allowed to
// upload from. An injected page ("attach a screenshot of your completed form") would otherwise
// exfiltrate exactly the images we just created.
const ReceiptsDirName = "receipts"
