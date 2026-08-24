package main

import (
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// TestEveryConfigFieldHasADocComment is the COMPLETENESS LINT. KOP-92 (#325)'s bar is that there is
// nothing about its own configuration the agent cannot explain, so every field of core.Config
// must carry a doc-comment that the generator can render. Adding a config field without
// documenting it fails here — completeness cannot silently regress.
//
// The comment must also follow Go doc convention (lead with the field name), because a
// preceding block that does NOT is treated as a tombstone/group note and is deliberately not
// adopted (a comment about a different identifier would be wrong self-knowledge).
func TestEveryConfigFieldHasADocComment(t *testing.T) {
	coreDir := filepath.Join(repoRootForTest(t), "internal", "core")
	recs, err := collectFieldRecords(coreDir)
	if err != nil {
		t.Fatalf("collect fields: %v", err)
	}
	if len(recs) == 0 {
		t.Fatal("no config fields discovered - the walk is broken")
	}

	var undocumented []string
	for _, r := range recs {
		if !r.HasDoc || strings.TrimSpace(r.Purpose) == "" {
			undocumented = append(undocumented, r.TOMLPath+" ("+r.Struct+"."+r.GoField+" at "+r.File+")")
		}
	}
	if len(undocumented) == 0 {
		return
	}
	sort.Strings(undocumented)
	t.Fatalf("%d config field(s) have no usable doc-comment; give each one a comment that leads with its field name, then run `just gen-config-doc`:\n  %s",
		len(undocumented), strings.Join(undocumented, "\n  "))
}
