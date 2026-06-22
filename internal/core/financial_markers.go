package core

import "strings"

// FinancialContentMarkers is the single source of truth for the lexical signals
// that mark a piece of memory content as financial. It is shared by:
//   - the memory classifier (internal/agent/memory), which gates the
//     'financial_event' episodic label on the stored content carrying one of
//     these markers, so non-financial replies are not miscategorized; and
//   - the db hygiene pass (internal/db), which quarantines pre-existing
//     'financial_event' rows that carry NONE of these markers (the 45
//     misclassified rows found in production: coding answers, capability blurbs,
//     guard rejections).
//
// Keep the two sides in lockstep by depending on this one list. All entries are
// lowercase; match against lower()ed content.
var FinancialContentMarkers = []string{
	"$", "usdc", "usdt", " eth", " sol", " btc", "chf", "usd",
	"transaction", "wallet", "payment", "balance", "treasury",
	"transfer", "deposit", "withdraw", "invoice", "refund",
}

// ContentHasFinancialMarker reports whether content carries any financial signal
// from FinancialContentMarkers (case-insensitive).
func ContentHasFinancialMarker(content string) bool {
	lower := strings.ToLower(content)
	for _, m := range FinancialContentMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}
