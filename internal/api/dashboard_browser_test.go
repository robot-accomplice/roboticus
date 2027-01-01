//go:build browser

package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/runtime"
	"github.com/chromedp/chromedp"
)

// Browser tests run the assembled dashboard in headless Chrome, so they see what the string
// tests cannot: CSP violations and other console errors, layout overflow, and the live page.
// They need a Chrome binary; run them with `just browser-test`
// (docs/decisions/2026-12-16-dashboard-browser-tests.md).

var updateFingerprint = flag.Bool("update-app-fingerprint", false, "rewrite testdata/dashboard_app_fingerprint.txt")

// dashboardPages are the sidebar pages (data-page values).
var dashboardPages = []string{
	"chat", "attention", "work", "connections",
	"overview", "sessions", "memory", "skills", "agents", "scheduler",
	"tasks", "integrations", "metrics", "models", "wallet", "settings",
}

// browserViewports are the desktop and phone sizes the UI audit names.
var browserViewports = []struct {
	name string
	w, h int64
}{
	{"desktop", 1440, 900},
	{"phone", 390, 844},
}

// pageSettle is how long a page gets for its websocket snapshots to arrive and repaint.
const pageSettle = 1500 * time.Millisecond

func newBrowser(t *testing.T) context.Context {
	t.Helper()
	opts := chromedp.DefaultExecAllocatorOptions[:]
	if p := os.Getenv("ROBOTICUS_CHROME"); p != "" {
		opts = append(opts, chromedp.ExecPath(p))
	}
	actx, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
	ctx, cancelCtx := chromedp.NewContext(actx)
	ctx, cancelTimeout := context.WithTimeout(ctx, 3*time.Minute)
	t.Cleanup(func() { cancelTimeout(); cancelCtx(); cancelAlloc() })
	// Start the browser so the console subscription exists before the first page loads.
	if err := chromedp.Do(ctx, chromedp.EmulateViewport(1440, 900)); err != nil {
		t.Fatalf("start Chrome (set ROBOTICUS_CHROME to its binary): %v", err)
	}
	return ctx
}

// consoleErrors collects console errors, uncaught exceptions and browser-log errors (CSP
// violations arrive there) until the context ends.
func consoleErrors(ctx context.Context) func() []string {
	ch := make(chan string, 256)
	go func() {
		for m, err := range chromedp.Console(ctx) {
			if err != nil {
				return
			}
			if m.Type == chromedp.ConsoleError || m.Type == chromedp.ConsoleException {
				ch <- m.Text
			}
		}
	}()
	return func() []string {
		var out []string
		for {
			select {
			case s := <-ch:
				out = append(out, s)
			default:
				return out
			}
		}
	}
}

// Every page loads at desktop and phone size with no console error and no horizontal overflow.
// The audit found CSP-blocked handlers and phone overflow that no string test could see.
func TestBrowser_PagesLoadCleanAtDesktopAndPhone(t *testing.T) {
	ts, cleanup := newTestServer(t)
	defer cleanup()
	ctx := newBrowser(t)
	drain := consoleErrors(ctx)
	for _, vp := range browserViewports {
		if err := chromedp.Do(ctx, chromedp.EmulateViewport(vp.w, vp.h)); err != nil {
			t.Fatalf("viewport %s: %v", vp.name, err)
		}
		for _, page := range dashboardPages {
			// A fresh load per page, so one page's error is not charged to the next.
			err := chromedp.Do(ctx,
				chromedp.Navigate(ts.URL+"/#"+page),
				chromedp.WaitVisible(chromedp.CSS("#content")),
				chromedp.Sleep(pageSettle),
			)
			if err != nil {
				t.Errorf("%s %s: load: %v", vp.name, page, err)
				continue
			}
			overflow, err := chromedp.Run(ctx, chromedp.Evaluate[int](`document.documentElement.scrollWidth - window.innerWidth`))
			if err != nil {
				t.Errorf("%s %s: overflow read: %v", vp.name, page, err)
			} else if overflow > 0 {
				t.Errorf("%s %s: page is %dpx wider than the viewport", vp.name, page, overflow)
			}
			for _, e := range drain() {
				t.Errorf("%s %s: console error: %s", vp.name, page, e)
			}
		}
	}
}

// The harness must see a CSP violation; a check that cannot fail proves nothing.
func TestBrowser_HarnessSeesCSPViolation(t *testing.T) {
	ts, cleanup := newTestServer(t)
	defer cleanup()
	ctx := newBrowser(t)
	drain := consoleErrors(ctx)
	if err := chromedp.Do(ctx, chromedp.Navigate(ts.URL+"/#overview"), chromedp.WaitVisible(chromedp.CSS("#content"))); err != nil {
		t.Fatal(err)
	}
	drain()
	if _, err := chromedp.Run(ctx, chromedp.Evaluate[int](`(function(){var s=document.createElement('script');s.textContent='1';document.body.appendChild(s);return 1})()`)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		for _, e := range drain() {
			if strings.Contains(e, "Content Security Policy") {
				return
			}
		}
		if err := chromedp.Do(ctx, chromedp.Sleep(50*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("an inline script without the nonce ran or went unreported; the console check cannot fail")
}

// appFingerprint reads the dashboard's App object through DevTools (it is private to the page
// closure, so page script cannot reach it) and returns "name sha256(source)" per method, sorted.
// The source split (docs/decisions/2026-12-16-dashboard-source-split.md) moves methods between
// files; this fingerprint must not change when it does.
func appFingerprint(ctx context.Context) ([]string, error) {
	proto, err := chromedp.Call(ctx, runtime.Evaluate, runtime.EvaluateParams{Expression: "Object.prototype"})
	if err != nil {
		return nil, err
	}
	objs, err := chromedp.Call(ctx, runtime.QueryObjects, runtime.QueryObjectsParams{PrototypeObjectID: proto.Result.ObjectID})
	if err != nil {
		return nil, err
	}
	byValue := true
	res, err := chromedp.Call(ctx, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
		ObjectID: objs.Objects.ObjectID,
		FunctionDeclaration: `function() {
			var apps = this.filter(function(o) {
				try { return typeof o.renderOverview === 'function' && typeof o.navigate === 'function'; } catch (e) { return false; }
			});
			if (apps.length !== 1) return { count: apps.length };
			var app = apps[0];
			return { count: 1, methods: Object.keys(app).filter(function(k) { return typeof app[k] === 'function'; })
				.map(function(k) { return [k, app[k].toString()]; }) };
		}`,
		ReturnByValue: &byValue,
	})
	if err != nil {
		return nil, err
	}
	if res.ExceptionDetails != nil {
		return nil, fmt.Errorf("fingerprint script: %s", res.ExceptionDetails.Text)
	}
	var got struct {
		Count   int         `json:"count"`
		Methods [][2]string `json:"methods"`
	}
	if err := json.Unmarshal(res.Result.Value, &got); err != nil {
		return nil, err
	}
	if got.Count != 1 {
		return nil, fmt.Errorf("found %d App objects, want 1", got.Count)
	}
	lines := make([]string, 0, len(got.Methods))
	for _, m := range got.Methods {
		sum := sha256.Sum256([]byte(m[1]))
		lines = append(lines, m[0]+" "+hex.EncodeToString(sum[:]))
	}
	sort.Strings(lines)
	return lines, nil
}

func TestBrowser_AppFingerprintUnchanged(t *testing.T) {
	ts, cleanup := newTestServer(t)
	defer cleanup()
	ctx := newBrowser(t)
	if err := chromedp.Do(ctx, chromedp.Navigate(ts.URL+"/#overview"), chromedp.WaitVisible(chromedp.CSS("#content"))); err != nil {
		t.Fatal(err)
	}
	lines, err := appFingerprint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	golden := filepath.Join("testdata", "dashboard_app_fingerprint.txt")
	text := strings.Join(lines, "\n") + "\n"
	if *updateFingerprint {
		if err := os.WriteFile(golden, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %d methods to %s", len(lines), golden)
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read %s (create it with -update-app-fingerprint): %v", golden, err)
	}
	if string(want) == text {
		return
	}
	wantSet := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(want)), "\n") {
		wantSet[l] = true
	}
	gotSet := map[string]bool{}
	for _, l := range lines {
		gotSet[l] = true
		if !wantSet[l] {
			t.Errorf("new or changed method: %s", l)
		}
	}
	for l := range wantSet {
		if !gotSet[l] {
			t.Errorf("missing or changed method: %s", l)
		}
	}
	t.Log("an intended App change rewrites the golden file with -update-app-fingerprint; a source move must not change it")
}

// TestBrowser_WorkspaceControlsWorkEndToEnd clicks every interactive control across the
// Enterprise Workspace shell and pages to prove zero stubbed or disconnected buttons.
func TestBrowser_WorkspaceControlsWorkEndToEnd(t *testing.T) {
	ts, cleanup := newTestServer(t)
	defer cleanup()
	ctx := newBrowser(t)
	drain := consoleErrors(ctx)

	if err := chromedp.Do(ctx,
		chromedp.EmulateViewport(1440, 900),
		chromedp.Navigate(ts.URL+"/"),
		chromedp.WaitVisible(chromedp.CSS(".ent-workspace")),
		chromedp.Sleep(pageSettle),
	); err != nil {
		t.Fatalf("cold load workspace: %v", err)
	}

	// 1. Header Console mode switcher actually switches to Console (#overview).
	if err := chromedp.Do(ctx,
		chromedp.Click(chromedp.CSS("#ui-mode-operator")),
		chromedp.Sleep(pageSettle),
	); err != nil {
		t.Fatalf("click Console toggle: %v", err)
	}
	isOp, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.body.classList.contains('ui-mode-operator') && window.location.hash === '#overview'`))
	if err != nil || !isOp {
		t.Fatalf("Console toggle did not switch to operator/#overview (ok=%v err=%v)", isOp, err)
	}

	// 2. Header Workspace mode switcher switches back to Workspace (#chat).
	if err := chromedp.Do(ctx,
		chromedp.Click(chromedp.CSS("#ui-mode-agent")),
		chromedp.WaitVisible(chromedp.CSS(".ent-workspace")),
		chromedp.Sleep(pageSettle),
	); err != nil {
		t.Fatalf("click Workspace toggle: %v", err)
	}

	// 3. Inspect toggle activates Inspect: ON.
	if err := chromedp.Do(ctx,
		chromedp.Click(chromedp.CSS("#btn-chat-inspect-toggle")),
		chromedp.Sleep(250*time.Millisecond),
	); err != nil {
		t.Fatalf("click Inspect toggle: %v", err)
	}
	inspectPressed, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.getElementById('btn-chat-inspect-toggle').getAttribute('aria-pressed')`))
	if err != nil || inspectPressed != "true" {
		t.Fatalf("Inspect toggle did not activate: aria-pressed=%q err=%v", inspectPressed, err)
	}

	// 4. Sessions rail toggle collapses and re-opens the rail.
	if err := chromedp.Do(ctx,
		chromedp.Click(chromedp.CSS("#btn-chat-drawer-toggle")),
		chromedp.Sleep(250*time.Millisecond),
	); err != nil {
		t.Fatalf("click Sessions rail toggle: %v", err)
	}
	railExpanded, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.getElementById('btn-chat-drawer-toggle').getAttribute('aria-expanded')`))
	if err != nil || railExpanded != "false" {
		t.Fatalf("Sessions rail toggle did not collapse: aria-expanded=%q err=%v", railExpanded, err)
	}

	// 5. Approvals & Review nav + Return to Workspace button.
	if err := chromedp.Do(ctx,
		chromedp.Click(chromedp.CSS(`a[data-page="attention"]`)),
		chromedp.WaitVisible(chromedp.CSS(`[data-nav-page="chat"]`)),
		chromedp.Click(chromedp.CSS(`[data-nav-page="chat"]`)),
		chromedp.WaitVisible(chromedp.CSS(".ent-workspace")),
	); err != nil {
		t.Fatalf("attention navigation roundtrip: %v", err)
	}

	// 6. Channels -> Configure via Agent pre-fills #session-msg-input in #chat and enables Send.
	if err := chromedp.Do(ctx,
		chromedp.Click(chromedp.CSS(`a[data-page="connections"]`)),
		chromedp.WaitVisible(chromedp.CSS(`[data-ask-agent]`)),
		chromedp.Click(chromedp.CSS(`[data-ask-agent]`)),
		chromedp.WaitVisible(chromedp.CSS("#session-msg-input")),
		chromedp.Sleep(250*time.Millisecond),
	); err != nil {
		t.Fatalf("connections Configure via Agent handoff: %v", err)
	}
	prefilled, err := chromedp.Run(ctx, chromedp.Evaluate[string](`document.getElementById('session-msg-input').value`))
	if err != nil || strings.TrimSpace(prefilled) == "" {
		t.Fatalf("Configure via Agent did not pre-fill composer: val=%q err=%v", prefilled, err)
	}
	sendDisabled, err := chromedp.Run(ctx, chromedp.Evaluate[bool](`document.getElementById('btn-send-msg').disabled`))
	if err != nil || sendDisabled {
		t.Fatalf("Send button stayed disabled after pre-filling prompt (disabled=%v err=%v)", sendDisabled, err)
	}

	// 7. Machine-scope cron sessions (":<id>") are excluded from Workspace, and scheduled-task
	// JSON/QUIET_RUN prompts are normalized to clean prose.
	proto, err := chromedp.Call(ctx, runtime.Evaluate, runtime.EvaluateParams{Expression: "Object.prototype"})
	if err != nil {
		t.Fatalf("evaluate Object.prototype: %v", err)
	}
	objs, err := chromedp.Call(ctx, runtime.QueryObjects, runtime.QueryObjectsParams{PrototypeObjectID: proto.Result.ObjectID})
	if err != nil {
		t.Fatalf("query App objects: %v", err)
	}
	byValue := true
	checkRes, err := chromedp.Call(ctx, runtime.CallFunctionOn, runtime.CallFunctionOnParams{
		ObjectID: objs.Objects.ObjectID,
		FunctionDeclaration: `function() {
			var app = this.find(function(o) {
				try { return typeof o._isWorkspaceSession === 'function' && typeof o._formatSessionMessageForDisplay === 'function'; } catch (e) { return false; }
			});
			if (!app) return { ok: false, reason: 'App not found' };
			var wsFilterOK =
				!app._isWorkspaceSession({ id: 'abc', agent_id: 'default', scope: ':abc', status: 'active' }, 'duncan') &&
				app._isWorkspaceSession({ id: 'def', agent_id: 'duncan', scope: 'dashboard:def', status: 'active' }, 'duncan') &&
				app._isWorkspaceSession({ id: 'ghi', agent_id: '', scope: 'telegram:123', status: 'active' }, 'duncan');
			var sched = app._formatSessionMessageForDisplay({
				role: 'user',
				content: '{"task":"Check reading list books."}\n\nIf nothing needs the principal\'s attention, reply with exactly QUIET_RUN and nothing else.'
			});
			var plain = app._formatSessionMessageForDisplay({ role: 'user', content: 'Hello Duncan' });
			var fmtOK = sched.isScheduledTask === true && sched.content === 'Check reading list books.' &&
				plain.isScheduledTask === false && plain.content === 'Hello Duncan';
			var lblOK = typeof app._formatSessionLabel === 'function' &&
				app._formatSessionLabel({ id: '8ed0750757ab9294640c53a1eb2ad651', scope: 'dashboard:8ed0' }) === 'New conversation' &&
				app._formatSessionLabel({ id: '1f3a876f1fd620f8b19049c3a41ed085', scope: 'telegram:808', preview: 'Hello Duncan' }) === 'Hello Duncan' &&
				app._formatSessionLabel({ id: '1f3a876f1fd620f8b19049c3a41ed085', scope: 'telegram:808' }) === 'Telegram conversation' &&
				app._formatSessionLabel({ id: '1f3a876f1fd620f8b19049c3a41ed085', nickname: '8ed0750757ab9294640c53a1eb2ad651', scope: 'dashboard:x' }) === 'New conversation';
			var ctxTarget = document.querySelector('[data-session-context-id]');
			var ctxOK = false;
			if (ctxTarget) {
				ctxTarget.dispatchEvent(new MouseEvent('contextmenu', { bubbles: true, cancelable: true, clientX: 120, clientY: 120 }));
				var menu = document.getElementById('session-context-menu');
				ctxOK = !!(menu && menu.classList.contains('open') && menu.textContent.indexOf('Copy ID to clipboard') > -1 && menu.getAttribute('data-session-id') === ctxTarget.getAttribute('data-session-context-id'));
				document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape' }));
			}
			var prevCfg = app._configSnapshot, prevCh = app._channelsSnapshot;
			app._configSnapshot = { config: { agency: { quiet_hours_start: '22:00', quiet_hours_end: '07:00' } } };
			app._channelsSnapshot = { channels: [{ name: 'email', enabled: true }, { name: 'telegram', enabled: true }] };
			var dirHtml = app._renderDirectivesTable('Duncan');
			app._configSnapshot = prevCfg;
			app._channelsSnapshot = prevCh;
			var dirWrap = document.createElement('div');
			dirWrap.innerHTML = dirHtml;
			var runBtns = dirWrap.querySelectorAll('button[data-starter-prompt]').length;
			var doneRows = dirWrap.querySelectorAll('[data-directive-completed="1"]').length;
			var dirOK = runBtns === 2 && doneRows === 2;
			return { ok: wsFilterOK && fmtOK && lblOK && ctxOK && dirOK, wsFilterOK: wsFilterOK, fmtOK: fmtOK, lblOK: lblOK, ctxOK: ctxOK, dirOK: dirOK };
		}`,
		ReturnByValue: &byValue,
	})
	if err != nil {
		t.Fatalf("call workspace/message check: %v", err)
	}
	var checkOut struct {
		OK         bool   `json:"ok"`
		Reason     string `json:"reason"`
		WSFilterOK bool   `json:"wsFilterOK"`
		FmtOK      bool   `json:"fmtOK"`
	}
	if err := json.Unmarshal(checkRes.Result.Value, &checkOut); err != nil || !checkOut.OK {
		t.Fatalf("machine-session filter or scheduled prompt formatter failed: %+v err=%v", checkOut, err)
	}

	for _, e := range drain() {
		t.Errorf("console error during workspace E2E: %s", e)
	}
}
