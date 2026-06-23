package updatecmd

import "testing"

// These encode the ABORT abort-criterion at the decision layer: a pack whose content
// hash changed must read as NOT current (so `upgrade` fetches it), and an unchanged
// pack must read as current (so it is skipped without a download). The pre-fix code
// gated on the frozen top-level manifest.Version and would have skipped a changed
// pack — the silent dead channel this hotfix closes.

func TestProviderPackCurrent(t *testing.T) {
	cases := []struct {
		name       string
		rec        *contentRecord
		advertised string
		want       bool
	}{
		{"no install record -> refresh", nil, "abc123", false},
		{"unchanged content -> skip", &contentRecord{SHA256: "abc123"}, "abc123", true},
		{"changed content -> refresh (the bug this fixes)", &contentRecord{SHA256: "old000"}, "new111", false},
		{"case-insensitive match -> skip", &contentRecord{SHA256: "ABC123"}, "abc123", true},
		{"missing advertised hash -> refresh", &contentRecord{SHA256: "abc123"}, "", false},
		{"missing installed hash -> refresh", &contentRecord{SHA256: ""}, "abc123", false},
	}
	for _, c := range cases {
		if got := providerPackCurrent(c.rec, ProviderPack{SHA256: c.advertised}); got != c.want {
			t.Errorf("%s: providerPackCurrent = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestProductKnowledgePackCurrent(t *testing.T) {
	rec := &contentRecord{SHA256: "eedaba7b"}
	if !productKnowledgePackCurrent(rec, &ProductKnowledgePack{SHA256: "eedaba7b"}) {
		t.Error("identical content hash should be current (skip)")
	}
	if productKnowledgePackCurrent(rec, &ProductKnowledgePack{SHA256: "changed99"}) {
		t.Error("changed content hash must NOT be current (refresh) — this is the dead-channel fix")
	}
	if productKnowledgePackCurrent(rec, nil) {
		t.Error("nil manifest pack should be treated as not current")
	}
	if productKnowledgePackCurrent(nil, &ProductKnowledgePack{SHA256: "eedaba7b"}) {
		t.Error("no install record should be treated as not current")
	}
}

func TestSkillsPackCurrent(t *testing.T) {
	rec := &skillsRecord{Files: map[string]string{"a.md": "h1", "b.md": "h2"}}

	if !skillsPackCurrent(rec, SkillPack{Files: map[string]string{"a.md": "h1", "b.md": "h2"}}) {
		t.Error("identical per-file hashes should be current (skip)")
	}
	if skillsPackCurrent(rec, SkillPack{Files: map[string]string{"a.md": "h1", "b.md": "CHANGED"}}) {
		t.Error("a changed skill file must NOT be current (refresh)")
	}
	if skillsPackCurrent(rec, SkillPack{Files: map[string]string{"a.md": "h1", "b.md": "h2", "c.md": "h3"}}) {
		t.Error("an added skill file must NOT be current (refresh)")
	}
	if skillsPackCurrent(rec, SkillPack{Files: map[string]string{"a.md": "h1"}}) {
		t.Error("a removed skill file must NOT be current (refresh)")
	}
	if skillsPackCurrent(rec, SkillPack{Files: map[string]string{}}) {
		t.Error("empty manifest file set should be treated as not current")
	}
	if skillsPackCurrent(nil, SkillPack{Files: map[string]string{"a.md": "h1"}}) {
		t.Error("no install record should be treated as not current")
	}
}
