// capability_wallet.go — the WALLET half of the capability domain, split from
// capability_domain.go (~500-line file cap).
//
// This is the money path, so the failures here are the ones that cost most and announce themselves
// least. All three are answerable from recorded state:
//
//	the wallet file        -- configured but not on disk
//	its passphrase         -- the wallet file exists and the keystore cannot open it, which the
//	                          poller's own banner calls "unrecoverable on the next start"
// No network call is made: both are filesystem and keystore queries.
//
// Whether the balance POLLER is still producing is a different question -- loop liveness rather
// than "could this work at all" -- and lives in the loops domain, which is where the rest of the
// recurring-work checks are.

package mechanic

import (
	"fmt"
	"os"
	"strings"
	"time"
)

const (
	// walletPassphraseSecret is the keystore entry the balance poller reads to open the wallet
	// file. It is the ONLY source (no env fallback since the deprecation migration).
	walletPassphraseSecret = "wallet_passphrase"
	// walletBalanceStaleIntervals is how many poll intervals may pass with no successful balance
	// write before the poller is treated as not working.
	//
	// It is a MULTIPLE of the operator's own configured interval rather than a fixed duration, so
	// a deliberately slow poll is not reported as broken. Ten is loose enough to ride out a
	// provider blip or a laptop suspend and still notice within minutes on a default 60s poll.
	walletBalanceStaleIntervals = 10
	// walletBalanceStaleFloor bounds the above from below: a very short poll interval must not
	// make the detector hair-trigger.
	walletBalanceStaleFloor = 30 * time.Minute
)

// checkWalletReadiness reports a configured wallet that cannot work.
func (d capabilityDomain) checkWalletReadiness(report *DomainReport, a *CapabilityAnalysis) {
	path := strings.TrimSpace(d.cfg.Wallet.Path)
	if path == "" {
		return // no wallet configured: nothing is claimed, so nothing is broken
	}
	if _, err := os.Stat(path); err != nil {
		// Not a finding on its own: an unconfigured instance has no wallet file and never will
		// until one is created. Reporting it would fire on every install that does not use the
		// wallet, which is most of them.
		return
	}
	a.WalletChecked = true

	// The wallet file exists, so this instance HAS a wallet. From here, anything missing is a
	// capability the operator believes they have.
	if d.keystore != nil && d.keystore.IsUnlocked() && strings.TrimSpace(d.keystore.GetOrEmpty(walletPassphraseSecret)) == "" {
		report.Proposed = append(report.Proposed, Action{
			Summary: fmt.Sprintf("a wallet file exists at %q but %q is not in the keystore: the wallet cannot be opened", path, walletPassphraseSecret),
			Remediation: "restore the passphrase with `roboticus keys set " + walletPassphraseSecret + "`. " +
				"Without it the wallet file is inert -- balances stop updating and no payment can be signed -- and " +
				"if the passphrase is lost entirely the funds it controls are unreachable.",
		})
	}
}

// sqliteTimeLayouts are the stamp formats a `datetime('now')` column can hold. SQLite writes
// "2006-01-02 15:04:05" in UTC, but rows written by Go code through a time.Time bind carry RFC3339,
// so both are accepted rather than one being assumed and the other silently unparseable.
var sqliteTimeLayouts = []string{"2006-01-02 15:04:05", time.RFC3339, time.RFC3339Nano, "2006-01-02"}

// parseSQLiteTimestamp reads a stored timestamp as UTC. A bare "2006-01-02 15:04:05" has no zone,
// and SQLite's datetime('now') is UTC, so it is parsed as UTC rather than local -- reading it as
// local would put every stamp hours off and make a fresh row look stale (or a stale one fresh).
func parseSQLiteTimestamp(raw string) (time.Time, error) {
	raw = strings.TrimSpace(raw)
	var err error
	for _, layout := range sqliteTimeLayouts {
		var t time.Time
		if t, err = time.ParseInLocation(layout, raw, time.UTC); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, fmt.Errorf("unrecognized timestamp %q: %w", raw, err)
}
