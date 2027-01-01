package db

import (
	"fmt"
	"strings"

	"roboticus/internal/core"
)

// CronLegacyCreatorAuthority is what a NULL cron_jobs.creator_authority resolves to: a job that
// existed before the column (migration 100). SelfGenerated is the authority every cron run had
// before the column existed, so upgrade changes nothing for existing jobs. No new row can be NULL:
// CronRepository.CreateJob always writes the creator.
const CronLegacyCreatorAuthority = core.AuthoritySelfGenerated

// CronCreatorAuthorityFromColumn decodes cron_jobs.creator_authority. NULL is a legacy row
// (CronLegacyCreatorAuthority). A value that does not parse resolves to External, so a corrupt
// or hand-written value can only lose authority, never gain it.
func CronCreatorAuthorityFromColumn(stored *string) core.AuthorityLevel {
	if stored == nil {
		return CronLegacyCreatorAuthority
	}
	if level, ok := core.ParseAuthorityLevel(*stored); ok {
		return level
	}
	return core.AuthorityExternal
}

// cronAuthorityColumnValue encodes a level for cron_jobs.creator_authority. An out-of-range level
// encodes as External (see core.AuthorityName).
func cronAuthorityColumnValue(level core.AuthorityLevel) string {
	return core.AuthorityName(level)
}

// CronCreatorAuthorityLowerClause returns an UPDATE set clause that lowers the stored creator
// authority to min(stored, updater) in the same statement as the rest of the update. Doing it in
// SQL, not read-then-write in Go, means two concurrent updates cannot interleave so that a Peer's
// payload is left stored under an Operator's authority.
//
// The rank expression decodes the column exactly as CronCreatorAuthorityFromColumn does: NULL is
// the legacy level, every recognised name (aliases included) is its level, anything else is
// External.
func CronCreatorAuthorityLowerClause(updater core.AuthorityLevel) (string, []any) {
	name := cronAuthorityColumnValue(updater)
	level, _ := core.ParseAuthorityLevel(name)
	clause := "creator_authority = CASE WHEN (" + cronAuthorityRankSQL() + ") <= ? THEN creator_authority ELSE ? END"
	return clause, []any{int(level), name}
}

func cronAuthorityRankSQL() string {
	var b strings.Builder
	fmt.Fprintf(&b, "CASE WHEN creator_authority IS NULL THEN %d", int(CronLegacyCreatorAuthority))
	for _, name := range core.ValidAuthorityNames() {
		level, _ := core.ParseAuthorityLevel(name)
		fmt.Fprintf(&b, " WHEN creator_authority = '%s' THEN %d", name, int(level))
	}
	fmt.Fprintf(&b, " ELSE %d END", int(core.AuthorityExternal))
	return b.String()
}
