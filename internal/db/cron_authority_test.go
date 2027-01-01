package db

import (
	"context"
	"testing"

	"roboticus/internal/core"
)

// Upgrade path: a database from before migration 100 gains the column, and the jobs it already
// had come through as NULL, which resolves to SelfGenerated, the authority they always ran at.
func TestMigration100_LegacyCronJobsKeepSelfGenerated(t *testing.T) {
	store := testStore(t)
	ctx := context.Background()
	if _, err := store.writeDB.Exec(`ALTER TABLE cron_jobs DROP COLUMN creator_authority`); err != nil {
		t.Fatalf("simulate pre-100 schema: %v", err)
	}
	if _, err := store.writeDB.Exec(`DELETE FROM schema_version WHERE version >= 100`); err != nil {
		t.Fatalf("rewind schema version: %v", err)
	}
	if _, err := store.writeDB.Exec(
		`INSERT INTO cron_jobs (id, name, enabled, schedule_kind, schedule_expr, agent_id, payload_json) VALUES ('old', 'old', 1, 'cron', '0 * * * *', 'a1', '{}')`); err != nil {
		t.Fatalf("seed legacy job: %v", err)
	}

	if err := store.runMigrations(); err != nil {
		t.Fatalf("runMigrations: %v", err)
	}

	got, err := NewCronRepository(store).CreatorAuthority(ctx, "old")
	if err != nil {
		t.Fatalf("read creator authority after upgrade: %v", err)
	}
	if got != core.AuthoritySelfGenerated {
		t.Fatalf("legacy job resolved to %v after upgrade; want SelfGenerated", got)
	}
}

// The stored name round-trips to the same level for every real level, and an unrecognised value
// can only lose authority.
func TestCronCreatorAuthorityColumn_RoundTripsAndFailsLow(t *testing.T) {
	for _, level := range []core.AuthorityLevel{core.AuthorityExternal, core.AuthorityPeer, core.AuthoritySelfGenerated, core.AuthorityOperator} {
		name := cronAuthorityColumnValue(level)
		if got := CronCreatorAuthorityFromColumn(&name); got != level {
			t.Fatalf("%v stored as %q decodes to %v", level, name, got)
		}
	}
	for _, bad := range []string{"", "root", "operator", "None"} {
		if got := CronCreatorAuthorityFromColumn(&bad); got != core.AuthorityExternal {
			t.Fatalf("unrecognised stored value %q decoded to %v; want External", bad, got)
		}
	}
	if got := cronAuthorityColumnValue(core.AuthorityLevel(42)); got != core.AuthorityName(core.AuthorityExternal) {
		t.Fatalf("out-of-range level encoded as %q; want the External name", got)
	}
}
