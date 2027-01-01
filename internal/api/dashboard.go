package api

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"roboticus/internal/themestate"
	"net/http"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
)

//go:embed dashboard
var dashboardFS embed.FS

var eyesHTML = mustReadDashboardFile(dashboardFS, "dashboard/eyes.html")
var visionHTML = mustReadDashboardFile(dashboardFS, "dashboard/vision.html")

// dashboardParts lists each marker line in dashboard/index.html and the file that replaces it.
// The browser still gets one page, so the CSP nonce scheme and the routes do not change.
type dashboardPart struct{ marker, file string }

var dashboardParts = []dashboardPart{
	{"/*@css*/\n", "dashboard/dashboard.css"},
	{"/*@pages/sessions.js*/\n", "dashboard/pages/sessions.js"},
	{"/*@pages/memory.js*/\n", "dashboard/pages/memory.js"},
	{"/*@pages/skills.js*/\n", "dashboard/pages/skills.js"},
	{"/*@pages/scheduler.js*/\n", "dashboard/pages/scheduler.js"},
	{"/*@pages/tasks.js*/\n", "dashboard/pages/tasks.js"},
	{"/*@pages/integrations.js*/\n", "dashboard/pages/integrations.js"},
	{"/*@pages/metrics.js*/\n", "dashboard/pages/metrics.js"},
	{"/*@pages/wallet.js*/\n", "dashboard/pages/wallet.js"},
	{"/*@pages/models.js*/\n", "dashboard/pages/models.js"},
	{"/*@pages/agents.js*/\n", "dashboard/pages/agents.js"},
	{"/*@pages/context.js*/\n", "dashboard/pages/context.js"},
	{"/*@pages/settings.js*/\n", "dashboard/pages/settings.js"},
	{"/*@pages/overview.js*/\n", "dashboard/pages/overview.js"},
	{"/*@pages/chat.js*/\n", "dashboard/pages/chat.js"},
	{"/*@pages/attention.js*/\n", "dashboard/pages/attention.js"},
	{"/*@pages/work.js*/\n", "dashboard/pages/work.js"},
	{"/*@pages/connections.js*/\n", "dashboard/pages/connections.js"},
}

// dashboardHTML is the assembled page. It is built once, at package init.
var dashboardHTML = injectBuiltinThemes(assembleDashboard(dashboardFS, dashboardParts))

// Builtin theme markers. The palette stylesheet and the manifest list are generated from the
// Go theme catalog, the one source of the builtin palettes.
const (
	dashboardThemesCSSMarker    = "/*@themes*/\n"
	dashboardThemesJSONMarker   = "/*@builtin-themes*/[]"
	dashboardDefaultThemeMarker = "/*@default-theme*/''"
)

func injectBuiltinThemes(page string) string {
	manifests, err := json.Marshal(themestate.BuiltinThemes())
	if err != nil {
		panic(fmt.Sprintf("dashboard: marshal builtin themes: %v", err))
	}
	for marker, part := range map[string]string{
		dashboardThemesCSSMarker:    themestate.BuiltinThemeCSS(),
		dashboardThemesJSONMarker:   string(manifests),
		dashboardDefaultThemeMarker: strconv.Quote(themestate.DefaultThemeID),
	} {
		if n := strings.Count(page, marker); n != 1 {
			panic(fmt.Sprintf("dashboard: marker %q occurs %d times, want 1", marker, n))
		}
		page = strings.Replace(page, marker, part, 1)
	}
	return page
}

// assembleDashboard puts each part into its marker line in dashboard/index.html. A missing or
// repeated marker is a build defect, so it panics at init instead of serving a broken page.
func assembleDashboard(fsys fs.FS, parts []dashboardPart) string {
	page := mustReadDashboardFile(fsys, "dashboard/index.html")
	for _, p := range parts {
		if n := strings.Count(page, p.marker); n != 1 {
			panic(fmt.Sprintf("dashboard: marker %q occurs %d times in index.html, want 1", p.marker, n))
		}
		page = strings.Replace(page, p.marker, mustReadDashboardFile(fsys, p.file), 1)
	}
	return page
}

func mustReadDashboardFile(fsys fs.FS, name string) string {
	b, err := fs.ReadFile(fsys, name)
	if err != nil {
		panic(fmt.Sprintf("dashboard: read %s: %v", name, err))
	}
	return string(b)
}

// dashboardBootstrapAnchor is the SPA line the handler extends with the injected globals.
const dashboardBootstrapAnchor = "var BASE = '';"

// DashboardHandler serves the embedded SPA with CSP nonce injection.
// Each request gets a unique nonce injected into all <script> tags
// for Content-Security-Policy compliance.
//
// mintWSTicket is non-nil only when server.api_key is set. Then each page load gets a
// fresh single-use /ws ticket in WS_TICKET, so the browser can open /ws without the key.
// The route is loopback-only (DashboardLoopbackOnly), so only a local caller gets a ticket.
func DashboardHandler(mintWSTicket func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nonce := generateNonce()

		// Inject nonce into script tags, API_KEY = null, and the WS ticket.
		html := strings.Replace(dashboardHTML, dashboardBootstrapAnchor,
			dashboardBootstrapAnchor+" var API_KEY = null; var WS_TICKET = "+dashboardTicketLiteral(mintWSTicket)+";", 1)
		html = strings.ReplaceAll(html, "<script>", `<script nonce="`+nonce+`">`)

		// Truncate at </html> to strip any trailing garbage.
		if idx := strings.Index(html, "</html>"); idx >= 0 {
			html = html[:idx+len("</html>")]
		}

		csp := "default-src 'self'; " +
			"script-src 'self' 'nonce-" + nonce + "'; " +
			"style-src 'self' 'unsafe-inline' https://fonts.googleapis.com; " +
			"img-src 'self' data: https://kopos.ai; " +
			"font-src 'self' https://fonts.gstatic.com; " +
			"connect-src 'self' ws: wss: https://kopos.ai; " +
			"frame-ancestors 'none'"

		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("Expires", "0")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		if _, err := w.Write([]byte(html)); err != nil {
			log.Trace().Err(err).Msg("dashboard: response write failed")
		}
	}
}

// EyesHandler serves the standalone procedural Robot Eyes Expression window (/eyes)
// with the same CSP nonce and single-use /ws ticket bootstrap as DashboardHandler.
func EyesHandler(mintWSTicket func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nonce := generateNonce()
		html := strings.Replace(eyesHTML, dashboardBootstrapAnchor,
			dashboardBootstrapAnchor+" var API_KEY = null; var WS_TICKET = "+dashboardTicketLiteral(mintWSTicket)+";", 1)
		html = strings.ReplaceAll(html, "<script>", `<script nonce="`+nonce+`">`)
		csp := "default-src 'self'; " +
			"script-src 'self' 'nonce-" + nonce + "'; " +
			"style-src 'self' 'unsafe-inline'; " +
			"connect-src 'self' ws: wss:; " +
			"frame-ancestors 'self'"
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if _, err := w.Write([]byte(html)); err != nil {
			log.Trace().Err(err).Msg("eyes: response write failed")
		}
	}
}

// VisionHandler serves the live camera feed with real-time client-side object
// recognition bounding boxes and gaze overlay (/vision).
func VisionHandler(mintWSTicket func() string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nonce := generateNonce()
		html := strings.Replace(visionHTML, dashboardBootstrapAnchor,
			dashboardBootstrapAnchor+" var API_KEY = null; var WS_TICKET = "+dashboardTicketLiteral(mintWSTicket)+";", 1)
		html = strings.ReplaceAll(html, "<script>", `<script nonce="`+nonce+`">`)
		csp := "default-src 'self'; " +
			"script-src 'self' 'nonce-" + nonce + "' https://cdn.jsdelivr.net 'wasm-unsafe-eval'; " +
			"style-src 'self' 'unsafe-inline'; " +
			"img-src 'self' data: blob:; " +
			"connect-src 'self' ws: wss: https://cdn.jsdelivr.net https://storage.googleapis.com; " +
			"frame-ancestors 'self'"
		w.Header().Set("Content-Security-Policy", csp)
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Cache-Control", "no-store, max-age=0")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if _, err := w.Write([]byte(html)); err != nil {
			log.Trace().Err(err).Msg("vision: response write failed")
		}
	}
}

func generateNonce() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "fallback-nonce"
	}
	return hex.EncodeToString(b)
}

// dashboardTicketLiteral returns the JS literal for WS_TICKET: a quoted fresh ticket, or null
// when no key is set (loopback /ws needs no ticket then).
func dashboardTicketLiteral(mintWSTicket func() string) string {
	if mintWSTicket == nil {
		return "null"
	}
	// A ticket is "wst_" plus hex, so a Go-quoted string is a valid JS string literal.
	return strconv.Quote(mintWSTicket())
}
