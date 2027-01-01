package updatecmd

import (
	"roboticus/internal/textutil"
	"strings"
)

// Content-pack freshness is decided by per-pack CONTENT HASH, never by the registry
// manifest's single top-level Version. That Version was frozen at "0.11.0" across
// releases, and gating refresh on `installed.Version == manifest.Version` silently
// stranded every content update behind a number that never moved — `upgrade` printed
// "already at version 0.11.0" and skipped the fetch. The installed state already
// records each pack's content hash and the manifest already advertises the current
// per-pack hash; these predicates compare those, so a changed pack is fetched and an
// unchanged pack is skipped without a download. "Unknown" (missing record or missing
// advertised hash) is treated as NOT current, so the updater runs and self-corrects.

func providerPackCurrent(rec *contentRecord, pack ProviderPack) bool {
	return contentHashMatches(rec, pack.SHA256)
}

func productKnowledgePackCurrent(rec *contentRecord, pack *ProductKnowledgePack) bool {
	if pack == nil {
		return false
	}
	return contentHashMatches(rec, pack.SHA256)
}

func contentHashMatches(rec *contentRecord, advertised string) bool {
	if rec == nil {
		return false
	}
	installed := strings.TrimSpace(rec.SHA256)
	advertised = strings.TrimSpace(advertised)
	return installed != "" && advertised != "" && strings.EqualFold(installed, advertised)
}

// skillsPackCurrent compares the installed per-file hash map against the manifest's.
// Skills are distributed per-file (the manifest's single skills SHA is frequently
// null), so the file-hash map is the authoritative content identity.
func skillsPackCurrent(rec *skillsRecord, pack SkillPack) bool {
	return rec != nil && len(pack.Files) > 0 && sameFileHashes(rec.Files, pack.Files)
}

func sameFileHashes(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for name, ah := range a {
		bh, ok := b[name]
		if !ok || !strings.EqualFold(strings.TrimSpace(ah), strings.TrimSpace(bh)) {
			return false
		}
	}
	return true
}

// shortHash renders a content hash compactly for user-facing notes.
func shortHash(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 12 {
		return textutil.TruncateBytes(s, 12)
	}
	return s
}
