package daemon

import (
	"strings"
	"testing"

	"roboticus/internal/keystore"
)

// The operator must SEE that the boot rewrote every secret, and where the original is. The
// migration runs while boot suppresses structured logging, so this advisory is the only record the
// operator gets (v1.7.0 premortem, finding 1). A boot with no migration stays silent.
//
// Like its siblings, this calls adviseKeystoreMigration directly, so it does not prove the boot path
// calls it; the call sits beside the keystore open in phaseWallet.
func TestAdviseKeystoreMigration_TellsTheOperatorWhereTheOriginalIs(t *testing.T) {
	report := keystore.KeystoreMigrationReport{
		Attempted:  true,
		Migrated:   true,
		BackupPath: "/home/op/.roboticus/keystore.enc.pre-rename",
		Detail:     "keystore migrated to the current machine key; the pre-rename original is kept at /home/op/.roboticus/keystore.enc.pre-rename",
	}
	got := captureBootAdvisoriesForTest(t, func() { adviseKeystoreMigration(report) })
	if !strings.Contains(got, "keystore.enc.pre-rename") {
		t.Fatalf("the advisory must name the backup path, got %q", got)
	}
	if quiet := captureBootAdvisoriesForTest(t, func() { adviseKeystoreMigration(keystore.KeystoreMigrationReport{}) }); quiet != "" {
		t.Fatalf("a boot with no migration must stay silent, got %q", quiet)
	}
}
