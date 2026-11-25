package api

import (
	"crypto/subtle"
	"net/http"
	"net/url"

	"github.com/rs/zerolog/log"
)

// apiKeyHeader is the header a caller uses to present server.api_key.
// Authorization: Bearer <key> is the other accepted form.
const apiKeyHeader = "x-api-key"

// wsTicketQueryParam is the /ws query parameter that carries a single-use ticket.
const wsTicketQueryParam = "ticket"

// AccessSurface names the server surface a request wants to reach.
// The zero value is unknown, and DecideAccess denies it.
type AccessSurface int

const (
	// AccessSurfaceUnknown is a request with no declared surface. It is always denied.
	AccessSurfaceUnknown AccessSurface = iota
	// AccessSurfaceAPI is the REST API behind APIKeyAuth.
	AccessSurfaceAPI
	// AccessSurfaceWebSocket is the /ws control and event channel.
	AccessSurfaceWebSocket
	// AccessSurfaceDashboard is the embedded dashboard page (/ and /dashboard).
	AccessSurfaceDashboard
)

func (s AccessSurface) String() string {
	switch s {
	case AccessSurfaceAPI:
		return "api"
	case AccessSurfaceWebSocket:
		return "websocket"
	case AccessSurfaceDashboard:
		return "dashboard"
	default:
		return "unknown"
	}
}

// AccessReason is the stable, machine-readable cause of an access decision.
type AccessReason string

const (
	AccessReasonUnknownSurface           AccessReason = "unknown_surface"
	AccessReasonLoopbackNoKey            AccessReason = "loopback_no_key"
	AccessReasonNonLoopbackNoKey         AccessReason = "non_loopback_no_key"
	AccessReasonKeyMatched               AccessReason = "key_matched"
	AccessReasonKeyMissing               AccessReason = "key_missing"
	AccessReasonKeyInvalid               AccessReason = "key_invalid"
	AccessReasonTicketAccepted           AccessReason = "ticket_accepted"
	AccessReasonTicketInvalid            AccessReason = "ticket_invalid"
	AccessReasonTicketStoreMissing       AccessReason = "ticket_store_missing"
	AccessReasonDashboardLoopback        AccessReason = "dashboard_loopback"
	AccessReasonDashboardNonLoopback     AccessReason = "dashboard_non_loopback"
	AccessReasonDashboardHostNotLoopback AccessReason = "dashboard_host_not_loopback"
	AccessReasonDashboardForwarded       AccessReason = "dashboard_forwarded"
)

// AccessRequest is everything DecideAccess reads. Callers fill it from the request;
// DecideAccess reads nothing else, so every gate gets the same answer for the same facts.
type AccessRequest struct {
	Surface       AccessSurface
	ConfiguredKey string       // server.api_key; empty means loopback-only
	RemoteAddr    string       // raw transport peer address, never a forwarded header
	PresentedKey  string       // key from x-api-key or Authorization: Bearer
	Ticket        string       // /ws ticket query parameter
	Tickets       *TicketStore // ticket store; nil denies every ticket
	Host          string       // request Host header; the dashboard reads it when a key is set
	Forwarded     bool         // a proxy forwarding header is present (see forwardingHeaders)
}

// AccessDecision is the outcome of DecideAccess.
type AccessDecision struct {
	Allowed bool
	// Status is the HTTP status to send when Allowed is false.
	Status int
	Reason AccessReason
	// Unauthenticated is true when the caller proved no identity and was let in
	// only because it is on loopback with no key configured.
	Unauthenticated bool
}

func allow(reason AccessReason, unauthenticated bool) AccessDecision {
	return AccessDecision{Allowed: true, Reason: reason, Unauthenticated: unauthenticated}
}

func deny(status int, reason AccessReason) AccessDecision {
	return AccessDecision{Status: status, Reason: reason}
}

// DecideAccess is the one owner of the HTTP/WS access decision. APIKeyAuth, the
// dashboard loopback gate, and HandleWebSocket all call it. Any missing input fails closed.
//
//   - Dashboard: loopback only, key or no key. The page carries no secret except a
//     short-lived WS ticket, and only a loopback caller gets one. With a key, the Host must
//     also be a loopback name and no forwarding header may be present: a reverse proxy on
//     this host makes a remote caller look like loopback by RemoteAddr alone.
//   - API: with a key, the presented key must match. Without a key, loopback only, and the
//     request is marked unauthenticated.
//   - WebSocket: with a key, a matching presented key OR a valid single-use ticket. A nil
//     ticket store denies. Without a key, loopback only.
func DecideAccess(req AccessRequest) AccessDecision {
	switch req.Surface {
	case AccessSurfaceDashboard:
		return decideDashboard(req)
	case AccessSurfaceAPI:
		if req.ConfiguredKey == "" {
			return decideLoopbackNoKey(req.RemoteAddr)
		}
		return decidePresentedKey(req.ConfiguredKey, req.PresentedKey)
	case AccessSurfaceWebSocket:
		if req.ConfiguredKey == "" {
			return decideLoopbackNoKey(req.RemoteAddr)
		}
		// Check the key first, so a caller that holds the key never spends a ticket.
		if req.PresentedKey != "" {
			return decidePresentedKey(req.ConfiguredKey, req.PresentedKey)
		}
		if req.Tickets == nil {
			return deny(http.StatusUnauthorized, AccessReasonTicketStoreMissing)
		}
		if req.Ticket == "" || !req.Tickets.Validate(req.Ticket) {
			return deny(http.StatusUnauthorized, AccessReasonTicketInvalid)
		}
		return allow(AccessReasonTicketAccepted, false)
	default:
		return deny(http.StatusForbidden, AccessReasonUnknownSurface)
	}
}

// forwardingHeaders are the headers a reverse proxy adds to name the original client.
// Their presence on a loopback request means the real caller may be remote.
var forwardingHeaders = []string{"Forwarded", "X-Forwarded-For", "X-Real-IP", "True-Client-IP"}

// hasForwardingHeader reports whether any of forwardingHeaders is set on h.
func hasForwardingHeader(h http.Header) bool {
	for _, name := range forwardingHeaders {
		if h.Get(name) != "" {
			return true
		}
	}
	return false
}

func decideDashboard(req AccessRequest) AccessDecision {
	if !RemoteAddrIsLoopback(req.RemoteAddr) {
		return deny(http.StatusForbidden, AccessReasonDashboardNonLoopback)
	}
	if req.ConfiguredKey == "" {
		// No key: the page carries no ticket, so there is nothing a proxied caller can take.
		return allow(AccessReasonDashboardLoopback, true)
	}
	if req.Forwarded {
		return deny(http.StatusForbidden, AccessReasonDashboardForwarded)
	}
	if u, err := url.Parse("http://" + req.Host); err != nil || !loopbackHostname(u.Hostname()) {
		return deny(http.StatusForbidden, AccessReasonDashboardHostNotLoopback)
	}
	return allow(AccessReasonDashboardLoopback, false)
}

func decideLoopbackNoKey(remoteAddr string) AccessDecision {
	if RemoteAddrIsLoopback(remoteAddr) {
		return allow(AccessReasonLoopbackNoKey, true)
	}
	return deny(http.StatusForbidden, AccessReasonNonLoopbackNoKey)
}

func decidePresentedKey(configured, presented string) AccessDecision {
	if presented == "" {
		return deny(http.StatusUnauthorized, AccessReasonKeyMissing)
	}
	// Constant-time comparison to prevent timing attacks.
	if subtle.ConstantTimeCompare([]byte(presented), []byte(configured)) != 1 {
		return deny(http.StatusUnauthorized, AccessReasonKeyInvalid)
	}
	return allow(AccessReasonKeyMatched, false)
}

// accessDeniedMessage maps a deny reason to the JSON error body sent to the caller.
func accessDeniedMessage(reason AccessReason) string {
	switch reason {
	case AccessReasonNonLoopbackNoKey:
		return "no API key configured, loopback only"
	case AccessReasonKeyMissing:
		return "missing API key"
	case AccessReasonKeyInvalid:
		return "invalid API key"
	case AccessReasonTicketInvalid, AccessReasonTicketStoreMissing:
		return "invalid or expired ticket"
	case AccessReasonDashboardNonLoopback:
		return "dashboard is served to loopback only"
	case AccessReasonDashboardHostNotLoopback:
		return "dashboard requires a loopback Host when an API key is set"
	case AccessReasonDashboardForwarded:
		return "dashboard is not served through a proxy when an API key is set"
	default:
		return "access denied"
	}
}

// writeAccessDenied records the refusal and writes it. The log line is the RCA trail for
// a refused caller: which surface, which reason, which peer.
func writeAccessDenied(w http.ResponseWriter, r *http.Request, surface AccessSurface, d AccessDecision) {
	log.Info().
		Str("event", "access_denied").
		Str("surface", surface.String()).
		Str("reason", string(d.Reason)).
		Int("status", d.Status).
		Str("remote_addr", r.RemoteAddr).
		Str("host", r.Host).
		Bool("forwarded", hasForwardingHeader(r.Header)).
		Str("path", r.URL.Path).
		Msg("request refused by access decision")
	http.Error(w, `{"error":"`+accessDeniedMessage(d.Reason)+`"}`, d.Status)
}

// DashboardLoopbackOnly admits the dashboard page to loopback callers only.
func DashboardLoopbackOnly(apiKey string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			d := DecideAccess(AccessRequest{
				Surface:       AccessSurfaceDashboard,
				ConfiguredKey: apiKey,
				RemoteAddr:    r.RemoteAddr,
				Host:          r.Host,
				Forwarded:     hasForwardingHeader(r.Header),
			})
			if !d.Allowed {
				writeAccessDenied(w, r, AccessSurfaceDashboard, d)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
