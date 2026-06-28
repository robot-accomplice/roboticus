package db

import "testing"

// effectiveRetentionDays is the one piece of new logic the registry adds (the per-table DELETE is
// covered by the existing repairAged* tests via their delegating funcs). It must: take the
// caller's configurable retention when the rule pins none (0=AUTO), pin a fixed retention when set,
// and floor the result so a misconfigured zero/negative retention degrades to the floor rather than
// wiping the table.
func TestEffectiveRetentionDays(t *testing.T) {
	cases := []struct {
		name         string
		rule         retentionRule
		configurable int
		want         int
	}{
		{"configurable used when rule pins none", retentionRule{MinRetentionDays: 7}, 30, 30},
		{"configurable floored at min", retentionRule{MinRetentionDays: 7}, 3, 7},
		{"zero configurable degrades to the floor (not a wipe)", retentionRule{MinRetentionDays: 7}, 0, 7},
		{"negative configurable degrades to the floor", retentionRule{MinRetentionDays: 7}, -1, 7},
		{"fixed retention ignores the configurable value", retentionRule{RetentionDays: 45}, 999, 45},
	}
	for _, tc := range cases {
		if got := effectiveRetentionDays(tc.rule, tc.configurable); got != tc.want {
			t.Errorf("%s: effectiveRetentionDays = %d, want %d", tc.name, got, tc.want)
		}
	}
}
