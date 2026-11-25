package api

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"

	"github.com/rs/zerolog/log"
)

//go:embed dashboard_spa.html
var dashboardHTML string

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
