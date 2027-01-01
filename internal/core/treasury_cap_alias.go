package core

// HealAliases runs every post-parse alias resolution and self-heal, in one place.
//
// These were called as a loose sequence at two separate sites (the parser and the repair
// path), so healTreasuryCapAliases was added to one and silently absent from the other --
// the same site-not-class shape as the defect it was written to fix.
//
// That comment then repeated the mistake it describes. It said "both entry points get it
// by construction" while there were THREE: the parser, the repair path, and
// cmdutil.LoadConfig, which is the one `roboticus serve` uses. The daemon therefore ran with
// the treasury cap aliases UNRESOLVED -- the operator's $1/$5 believed, the $500/$2000
// defaults enforced, on irreversible on-chain authorizations. Exported so every config
// entry point outside this package can call it; it is idempotent and can only tighten.
func (c *Config) HealAliases() {
	if c.Memory.WorkingBudgetPct != 0 {
		c.Memory.WorkingBudget = c.Memory.WorkingBudgetPct
	}
	c.healThreatCautionCeiling()
	c.healSecurityAuthorities()
	c.healTreasuryCapAliases()
}

// healTreasuryCapAliases makes the alias caps actually mirror the enforced ones.
//
// config_types.go declares DailyCap as a "Go alias mirroring `daily_transfer_limit`" and
// TransferLimit as mirroring `hourly_transfer_limit`. The declaration was there; the
// mirroring never was. `roboticus config init` writes ONLY the aliases, and the parser
// overlays the file onto DefaultConfig(), so an operator who accepted the generated config
// had the DEFAULTS enforced -- $500/hour and $2000/day -- while believing their $1/$5 caps
// applied. That is 500x and 400x on irreversible, signed on-chain authorizations, and
// `wallet show` printed "Daily budget" from the inert alias, confirming the phantom cap back
// to them. Found by the v1.7.0 ABORT premortem; previously recorded unremediated as G086.
//
// THE MORE RESTRICTIVE VALUE WINS when the two disagree. A cap is a ceiling: resolving a
// disagreement upward would let a stale alias RAISE a limit the operator lowered, which is
// the one direction a fund-safety repair must never take. It also means this can only ever
// tighten an existing deployment, never loosen one.
func (c *Config) healTreasuryCapAliases() {
	c.Treasury.DailyTransferLimit = tighterCap(c.Treasury.DailyTransferLimit, c.Treasury.DailyCap)
	c.Treasury.HourlyTransferLimit = tighterCap(c.Treasury.HourlyTransferLimit, c.Treasury.TransferLimit)
	// Mirror BACK, so a reader of either name reports the value that is actually enforced.
	// cmd/wallet prints DailyCap as "Daily budget"; without this it keeps confirming a cap
	// that is not the one in force, which is what made the gap invisible to the operator.
	c.Treasury.DailyCap = c.Treasury.DailyTransferLimit
	c.Treasury.TransferLimit = c.Treasury.HourlyTransferLimit
}

// tighterCap returns the binding limit of the two.
//
// Zero means UNLIMITED in the enforcement path -- CheckDailyLimit and CheckHourlyLimit both
// skip a zero limit (internal/wallet/treasury.go) -- so a zero must never win by being
// numerically smallest. Treating it as the tightest cap would silently block all spending on
// any config that omits one of the pair, which is every config the init template writes.
func tighterCap(enforced, alias float64) float64 {
	switch {
	case alias <= 0:
		return enforced
	case enforced <= 0:
		return alias
	case alias < enforced:
		return alias
	default:
		return enforced
	}
}
