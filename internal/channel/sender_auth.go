package channel

import (
	netmail "net/mail"
	"strings"

	"roboticus/internal/mail"
)

// SenderAuthVerdict is the single decision about whether an inbound email really came from the
// domain in its From header. It holds both inputs so the caller can record why. It has no
// dependency on the database or the daemon, so it can move or be re-exported.
type SenderAuthVerdict struct {
	// Authenticated is true only when the provider's DMARC result is pass and aligned AND a local
	// DKIM signature passes and aligns.
	Authenticated bool
	// Reason says why Authenticated is false, or what made it true.
	Reason string
	// FromDomain is the domain of the From header that both checks were compared against.
	FromDomain string
	Provider   mail.AuthResults
	Local      []DKIMResult
}

// CombineSenderAuth merges the provider's Authentication-Results with the local DKIM check.
//
// Two independent checks are required because each has a blind spot. The provider result is a
// claim from a header we cannot re-derive. The local check proves the signature but knows
// nothing about the provider's SPF or DMARC policy. Any disagreement means NOT authenticated:
// a sender that satisfies only one of them has not proved anything the other contradicts.
//
// A local pass also needs the signing domain to align with From. A signature by an unrelated
// domain the attacker owns is valid DKIM and says nothing about the From domain.
//
// Alignment is a domain-suffix match: equal, or one is a subdomain of the other. That is
// narrower than DMARC relaxed alignment, which also accepts two sibling subdomains of one
// organizational domain. Computing the organizational domain needs the public suffix list, and a
// wrong guess would accept a different organization, so siblings fail closed.
func CombineSenderAuth(from string, provider mail.AuthResults, local []DKIMResult) SenderAuthVerdict {
	v := SenderAuthVerdict{Provider: provider, Local: local}
	addr, err := netmail.ParseAddress(from)
	if err != nil {
		v.Reason = "From header is not a parseable address"
		return v
	}
	v.FromDomain = strings.ToLower(addr.Address[strings.LastIndex(addr.Address, "@")+1:])

	switch {
	case !provider.Found:
		v.Reason = "no Authentication-Results from the configured authserv-id"
	case provider.DMARC != "pass":
		v.Reason = "provider DMARC result is not pass"
	case !domainsAlign(provider.HeaderFromDomain, v.FromDomain):
		v.Reason = "provider DMARC header.from does not align with the From domain"
	case !localDKIMPasses(local, v.FromDomain):
		v.Reason = "no local DKIM signature passed and aligned with the From domain"
	default:
		v.Authenticated = true
		v.Reason = "provider DMARC pass aligned and local DKIM pass aligned"
	}
	return v
}

func localDKIMPasses(results []DKIMResult, fromDomain string) bool {
	for _, r := range results {
		if r.Status == DKIMPass && domainsAlign(r.Domain, fromDomain) {
			return true
		}
	}
	return false
}

func domainsAlign(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}
