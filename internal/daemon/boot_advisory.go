package daemon

import (
	"fmt"
	"os"
	"sync"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
)

// bootAdvisoryQueue holds the structured re-emission of advisories raised while logging is suppressed.
var bootAdvisoryQueue struct {
	sync.Mutex
	pending []func()
}

// bootAdvisory surfaces an operator advisory raised DURING the styled boot sequence.
//
// THE DEFECT THIS CLOSES: boot runs inside core.SuppressLogging(), which sets the global zerolog level
// to Disabled so structured lines do not interleave with the styled boot steps. Every boot advisory
// was therefore emitted into a disabled logger and silently discarded - including
// warnUngatedBrowserEvaluate, which exists to tell the operator an RCE-equivalent tool is running
// ungated, and the unattended-camera advisory. Verified on a real boot: the captured log reached
// phase 12/12 with zero WRN lines while the advisories' own conditions were met.
//
// That is why a false claim in one of these messages could survive unnoticed for so long: nobody had
// ever seen it. An advisory nothing delivers is indistinguishable from an advisory nobody wrote.
//
// Both halves are needed and they serve different readers. The styled line reaches the OPERATOR
// watching the boot, in the sequence where the finding is relevant. The queued structured event
// reaches the RCA trail after logging is restored, where a field-searchable record belongs. Printing
// only the styled line would trade one invisibility for another.
func bootAdvisory(msg string, structured func()) {
	t := theme()
	warn, d, r := t.IconWarn(), t.Dim(), t.Reset()
	// Written straight to stderr rather than through zerolog, because zerolog is the thing that is
	// switched off here. Matches how bootStep/bootStepWarn render the rest of the sequence.
	fmt.Fprintf(os.Stderr, "  %s %s%s%s\n", warn, d, msg, r)
	if structured == nil {
		return
	}
	bootAdvisoryQueue.Lock()
	bootAdvisoryQueue.pending = append(bootAdvisoryQueue.pending, structured)
	bootAdvisoryQueue.Unlock()
}

// flushBootAdvisories re-emits the queued advisories as structured events.
//
// It MUST run after core.SuppressLogging's restore, or it would write into the same disabled logger
// and change nothing. Deferred registration order carries that: registering this defer BEFORE the
// suppressor's means it runs AFTER it, since defers unwind last-in-first-out.
func flushBootAdvisories() {
	bootAdvisoryQueue.Lock()
	pending := bootAdvisoryQueue.pending
	bootAdvisoryQueue.pending = nil
	bootAdvisoryQueue.Unlock()
	for _, emit := range pending {
		emit()
	}
}

// adviseKeystoreMigration shows what the pre-rename keystore migration did on this boot. It is the one
// unattended rewrite of every secret the agent holds, and it runs while boot suppresses structured
// logging, so its own log lines reach no one (v1.7.0 premortem, finding 1). Silent when no migration
// ran.
func adviseKeystoreMigration(report core.KeystoreMigrationReport) {
	if !report.Attempted {
		return
	}
	bootAdvisory(report.Detail, func() {
		log.Warn().Bool("migrated", report.Migrated).Str("backup", report.BackupPath).Msg("keystore: " + report.Detail)
	})
}
