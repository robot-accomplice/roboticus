package browser

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestReadPageJS_UsesNonOrdinalElementRefs(t *testing.T) {
	if strings.Contains(readPageJS, "var ref='e'+n") {
		t.Fatal("readPageJS must not emit sequential ordinal refs ('e'+n); KOP-89 requires non-ordinal refs")
	}
	if !strings.Contains(readPageJS, "function mkRef(i)") || !strings.Contains(readPageJS, "var ref=mkRef(n)") {
		t.Fatal("readPageJS must generate element refs via mkRef(n)")
	}

	// Verify the bijection used by mkRef across the full 150-element cap:
	// collision-free, valid under validateRef, and non-sequential.
	seen := make(map[string]int, 150)
	refs := make([]string, 150)
	for i := 0; i < 150; i++ {
		val := (i*refPermMultiplier + refPermOffset) % refPermModulus
		s := strconv.FormatInt(int64(val), 36)
		for len(s) < 3 {
			s = "0" + s
		}
		ref := "e" + s
		if err := validateRef(ref); err != nil {
			t.Fatalf("index %d produced invalid ref %q: %v", i, ref, err)
		}
		if prev, dup := seen[ref]; dup {
			t.Fatalf("collision between index %d and %d: %q", prev, i, ref)
		}
		seen[ref] = i
		refs[i] = ref
	}

	// No adjacent pair may look like sequential decimal numbers (eN, e(N+1)).
	for i := 1; i < len(refs); i++ {
		prevNum, err1 := strconv.Atoi(refs[i-1][1:])
		curNum, err2 := strconv.Atoi(refs[i][1:])
		if err1 == nil && err2 == nil && curNum == prevNum+1 {
			t.Fatalf("adjacent indices %d and %d produced sequential numeric refs %q -> %q", i-1, i, refs[i-1], refs[i])
		}
	}

	// Ensure the Go constants match the literals embedded in readPageJS.
	wantExpr := fmt.Sprintf("((i*%d+%d)%%%d).toString(36)", refPermMultiplier, refPermOffset, refPermModulus)
	if !strings.Contains(readPageJS, wantExpr) {
		t.Fatalf("readPageJS permutation expression drifted from Go constants; want %q", wantExpr)
	}
}
