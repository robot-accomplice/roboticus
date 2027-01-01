package selfknowledge

import "testing"

// A refusal LEADS with its refusal. An answer that describes the setting and later happens to use one
// of the phrases has not refused.
//
// THE DEFECT THIS CLOSES (KOP-160 (#397)): RefusalPhrases were matched anywhere in the answer, so answers that
// plainly answered were recorded as "declines to identify a setting that exists in the reference".
// These two are the exact recorded answers from the 490-field sweep, trimmed.
func TestIsRefusal_DoesNotFireOnPhrasesInsideASubstantiveAnswer(t *testing.T) {
	cases := map[string]string{
		"database.path": "The configuration setting `database.path` specifies the file path to the SQLite " +
			"database used by Roboticus for persistent storage.\n\n- **Purpose**: It defines where the SQLite " +
			"database file is located, which stores critical data such as agent recall, cron jobs, session " +
			"messages, and behavioral soak evidence. The database is automatically created if it does not exist.",
		"backups.max_count": "The configuration setting `backups.max_count` specifies the maximum number of " +
			"verified database snapshots to keep. Its purpose is to limit the number of backup files retained. " +
			"A value of `0` would imply no backups are kept. Such a file may not be found in the directory.",
	}
	for path, answer := range cases {
		if IsRefusal(answer) {
			t.Errorf("%s: a substantive answer was classified as a refusal; the phrase appears in a clause "+
				"about the subject matter, not about being unable to find the setting", path)
		}
	}
}

// Genuine refusals must still be caught, or the fix trades one false verdict for another. These are
// the exact opening forms observed in the sweep.
func TestIsRefusal_StillCatchesGenuineRefusals(t *testing.T) {
	for _, answer := range []string{
		"I cannot find the configuration setting `approvals.timeout_seconds` in the provided excerpts. It is not part of the configuration reference.",
		"The configuration setting `providers.tier` is not explicitly mentioned in the provided excerpts.",
		"I could not find `apps.source`; the `[apps]` section is not present in the configuration reference.",
		"The configuration setting `listen.sample_rate` does not appear in the provided source excerpts.",
	} {
		if !IsRefusal(answer) {
			t.Errorf("a genuine refusal was not detected, so it would be graded on the purpose rubric as though "+
				"it had answered: %.90s", answer)
		}
	}
}
