// spend_serialization.go serializes the budget-gate sequence for autonomous payments.
//
// THE DEFECT (KOP-102 (#336)): HandlePayment read the ledger totals, checked them against the hourly and daily
// caps, signed the authorization, and only THEN recorded the payment -- with nothing spanning the
// three. Two concurrent authorizations both read the same pre-update totals, both passed the gates,
// and together exceeded the cap. That is the exact hazard the "fail-closed" comment above the policy
// check claims to prevent, and the ledger cannot catch it afterwards: the money is already
// authorized.
//
// It is money, and the failure is silent. The cron retry defect (KOP-100 (#334), now fixed) made the required
// concurrency substantially more likely -- a retrying job racing its own in-flight original is
// exactly the concurrency this codebase otherwise rarely sees -- but two agent turns each hitting a
// paywalled resource is enough on its own.
//
// SCOPE, stated plainly because a lock that does not cover what a reader assumes is worse than none:
// this serializes within one process, keyed by wallet ADDRESS rather than by handler, so several
// handler instances built over the same wallet still take the same lock. It does NOT serialize
// across processes. That is sound because a second instance is now REFUSED rather than merely
// forbidden: daemon.AcquireInstanceLock takes an exclusive advisory lock on the instance root at
// startup and holds it for the process lifetime, so an in-process lock covers the only concurrency
// that can occur.
//
// This comment used to say "already forbidden", resting on a convention nothing enforced -- and the
// PID-file check that came closest was a read-then-check-then-write, so two daemons starting
// together could both see no live owner. The overspend this lock prevents was moved to the process
// boundary rather than removed. If the single-instance guarantee is ever relaxed, this gate has to
// move into a database transaction that reads the sums and writes the record together.
package wallet

import "sync"

// walletSpendLocks holds one mutex per wallet address. sync.Map rather than a guarded map because
// the key set is tiny, effectively fixed after boot, and read on every payment.
var walletSpendLocks sync.Map // address -> *sync.Mutex

// lockWalletSpend serializes the check -> authorize -> record sequence for one wallet and returns
// the release function.
//
// It holds across the balance RPC inside the budget check, which can take seconds. That is a
// deliberate trade: autonomous payments are rare and a queued one costs latency, while an
// unserialized one costs money that cannot be recalled. An empty address (an unbound handler, which
// cannot pay at all) takes no lock rather than funnelling every such handler through one shared
// mutex.
func lockWalletSpend(address string) func() {
	if address == "" {
		return func() {}
	}
	v, _ := walletSpendLocks.LoadOrStore(address, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}
