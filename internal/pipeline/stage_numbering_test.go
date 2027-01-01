package pipeline

import (
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"roboticus/internal/pipeline/trace"
)

var (
	stageEntryRE  = regexp.MustCompile(`(?m)^//\s+(\d+)\. `)
	readmeStageRE = regexp.MustCompile(`(\d+)-stage pipeline`)
)

// THREE SOURCES USED TO DISAGREE about how many stages this pipeline has, and the numbering is
// load-bearing: it is how the pipeline is referred to in comments, in docs/ and in issue threads,
// so "stage 11" resolved differently depending on which document the reader trusted. The README
// said 12, a dependency matrix in stage_deps.go said 17, and the inline markers said neither
// (KOP-134 (#368)). The matrix is deleted (KOP-129 (#363)); this pins the remaining two together.
func TestStageNumbering_ReadmeMatchesTheAuthoritativeList(t *testing.T) {
	t.Parallel()

	src, err := os.ReadFile("pipeline_run.go")
	if err != nil {
		t.Fatalf("read pipeline_run.go: %v", err)
	}
	stages := stageEntryRE.FindAllSubmatch(src, -1)
	if len(stages) == 0 {
		t.Fatal("the authoritative stage list in pipeline_run.go's Run doc comment is gone or no " +
			"longer matches `//  N. `; that list is what every other count is checked against")
	}

	readme, err := os.ReadFile(filepath.Join("..", "..", "README.md"))
	if err != nil {
		t.Fatalf("read README.md: %v", err)
	}
	m := readmeStageRE.FindSubmatch(readme)
	if m == nil {
		t.Fatal("README no longer states an N-stage pipeline; if the claim was removed deliberately, " +
			"remove this assertion in the same diff")
	}
	claimed, err := strconv.Atoi(string(m[1]))
	if err != nil {
		t.Fatalf("parse README stage count: %v", err)
	}
	if claimed != len(stages) {
		t.Errorf("README claims a %d-stage pipeline; the authoritative list in pipeline_run.go has "+
			"%d major stages.\n\nThe list is the authority. Update the README, not the list -- and "+
			"remember stage numbers are stable identifiers, so an inserted stage takes a decimal "+
			"rather than renumbering its successors.", claimed, len(stages))
	}
	if got := trace.MajorStageCount(); got != len(stages) {
		t.Errorf("trace.MajorStageCount() = %d, want %d to match pipeline_run.go's major stages", got, len(stages))
	}
}

// The decimal insertions must stay documented. They exist precisely because renumbering would
// invalidate every citation of a stage number, so an undocumented one is a stage nobody can look up.
func TestStageNumbering_DecimalInsertionsAreDocumented(t *testing.T) {
	t.Parallel()

	doc, err := os.ReadFile("pipeline_run.go")
	if err != nil {
		t.Fatalf("read pipeline_run.go: %v", err)
	}
	docText := string(doc)

	entries, err := filepath.Glob("pipeline_run*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	marker := regexp.MustCompile(`// Stage (\d+\.\d+)`)
	seen := map[string]bool{}
	for _, path := range entries {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		src, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		for _, m := range marker.FindAllStringSubmatch(string(src), -1) {
			seen[m[1]] = true
		}
	}
	for stage := range seen {
		if !strings.Contains(docText, stage+" ") {
			t.Errorf("stage %s is marked in the run path but absent from the authoritative list in "+
				"Run's doc comment. A decimal stage nobody can look up is worse than a renumbered "+
				"one, because it reads as a typo.", stage)
		}
		if _, ok := trace.LookupStageByDecimal(stage); !ok {
			t.Errorf("stage %s is marked in the run path but absent from trace.StageRegistry (internal/pipeline/trace/stages.go)", stage)
		}
	}
}

// Pipeline stages must start spans via BeginStage(trace.Stage...) rather than raw
// BeginSpan("...") string literals so stage names and decimal log IDs cannot drift (#452).
func TestStageNumbering_PipelineUsesTypedBeginStage(t *testing.T) {
	t.Parallel()

	patterns := []string{"*.go", filepath.Join("directturn", "*.go")}
	for _, pattern := range patterns {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatalf("glob %q: %v", pattern, err)
		}
		for _, path := range matches {
			if strings.HasSuffix(path, "_test.go") {
				continue
			}
			data, rerr := os.ReadFile(path)
			if rerr != nil {
				t.Fatalf("read %s: %v", path, rerr)
			}
			if strings.Contains(string(data), ".BeginSpan(") {
				t.Errorf("%s uses raw .BeginSpan(...) instead of typed .BeginStage(trace.Stage...)", path)
			}
		}
	}
}
