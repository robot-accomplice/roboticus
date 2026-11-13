package core

// SenderAuthResult is the recorded outcome of checking who really sent an inbound message. It is
// a typed claim input, never text the model reads: the Header field holds sender-influenced
// bytes and must not be rendered into a prompt.
//
// A nil *SenderAuthResult means no check ran. Policy treats nil exactly like Authenticated=false.
type SenderAuthResult struct {
	// Authenticated is the final verdict: the provider's DMARC result is pass and aligned AND a
	// local DKIM signature passes and aligns.
	Authenticated bool `json:"authenticated"`
	// Reason says why Authenticated is false, or what made it true.
	Reason string `json:"reason"`
	// FromDomain is the domain of the From header the checks were compared against.
	FromDomain string `json:"from_domain,omitempty"`
	// AuthservID is the configured authserv-id the provider header was matched against.
	AuthservID string `json:"authserv_id,omitempty"`
	// SPF, DKIM and DMARC are the provider's lowercase result words. Empty when not reported.
	SPF   string `json:"spf,omitempty"`
	DKIM  string `json:"dkim,omitempty"`
	DMARC string `json:"dmarc,omitempty"`
	// HeaderFromDomain is the DMARC header.from domain the provider evaluated.
	HeaderFromDomain string `json:"header_from_domain,omitempty"`
	// Aligned is true when HeaderFromDomain aligns with FromDomain.
	Aligned bool `json:"aligned"`
	// Header is the exact bytes of the provider Authentication-Results header that was used, folds
	// included. Empty when no header from AuthservID was found. Audit record only.
	Header string `json:"header,omitempty"`
	// LocalDKIM is the JSON array of local DKIM verification results, as recorded.
	LocalDKIM string `json:"local_dkim,omitempty"`
}

// DMARCAligned reports whether the provider said DMARC pass for a domain that aligns with From.
func (r *SenderAuthResult) DMARCAligned() bool {
	return r != nil && r.DMARC == "pass" && r.Aligned
}
