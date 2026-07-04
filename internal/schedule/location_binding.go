package schedule

import (
	"regexp"
	"strings"
)

// locationPlaceholderRE matches the unbound location placeholders a
// natural-language scheduled task may carry when its author never pinned a
// concrete place (e.g. "daily weather in current location"). Alternatives are
// ordered longest-first so "my current location" wins over "current location"
// at the same position; \b anchors keep the match whole-phrase (so "recurrent
// location" is left alone). Case-insensitive because NL authoring varies.
var locationPlaceholderRE = regexp.MustCompile(`(?i)\b(?:my current location|current location|my location)\b`)

// BindLocationPlaceholders replaces unbound location placeholders in a scheduled
// task's content with homeLocation. It is a strict no-op when homeLocation is
// empty or whitespace (nothing to bind to), so instances without a configured
// home location keep their existing behavior. This runs at cron execution — not
// at creation — so the binding stays live: changing the configured home location
// retargets already-scheduled location-relative tasks on their next run.
func BindLocationPlaceholders(content, homeLocation string) string {
	homeLocation = strings.TrimSpace(homeLocation)
	if homeLocation == "" {
		return content
	}
	return locationPlaceholderRE.ReplaceAllString(content, homeLocation)
}
