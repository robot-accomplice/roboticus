package daemon

import (
	"net"
	"strconv"

	"github.com/rs/zerolog/log"

	"roboticus/internal/api"
	"roboticus/internal/core"
	"roboticus/internal/netguard"
)

// announceAPIBind prints the address the API listener uses, and warns when it is not loopback
// (KOP-429). The banner used to print "localhost" whatever server.bind said, so a 0.0.0.0 bind
// was shown as loopback-only. The dashboard line stays loopback: the dashboard serves loopback
// callers only.
//
// It ADVISES and does not restrict: a non-loopback bind is a valid, deliberate configuration
// (config validation accepts it, and server.api_key guards it). The warning goes through
// bootAdvisory because zerolog is off during boot, and into the system-warning registry so the
// dashboard shows it after boot.
func announceAPIBind(srv api.ServerConfig) {
	bootDetail("bind", srv.Addr())
	bootDetail("dashboard", "http://"+net.JoinHostPort("localhost", strconv.Itoa(srv.Port)))
	if netguard.IsLoopbackHost(srv.Bind) {
		return
	}
	msg := "the API listens on " + srv.Addr() + ", which is not a loopback address: other hosts on the network can reach it"
	bootAdvisory(msg, func() {
		log.Warn().
			Str("event", "api_bind_not_loopback").
			Str("bind", srv.Addr()).
			Bool("api_key_set", srv.APIKey != "").
			Msg(msg)
	})
	core.AddSystemWarning(core.SystemWarning{
		Code:     core.WarningCodeAPIBindNotLoopback,
		Title:    "API listens on a non-loopback address",
		Detail:   msg,
		Remedy:   "Set server.bind to localhost unless other hosts must reach the API. If they must, set server.api_key.",
		Severity: core.SystemWarningSeverityHigh,
	})
}
