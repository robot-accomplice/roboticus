package modelbench

import (
	"context"
	"path/filepath"
	"testing"

	"roboticus/internal/db"
	"roboticus/internal/llm"
)

func TestRescoreExerciseResults_CodingPassGateMatchesLiveRun(t *testing.T) {
	store, err := db.Open(filepath.Join(t.TempDir(), "rescore-coding-321.db"))
	if err != nil {
		t.Fatalf("db.Open: %v", err)
	}
	defer func() { _ = store.Close() }()

	prompt := "Write a Go function `func Balanced(s string) string` that returns \"true\" if every (), [], and {} in s is correctly matched and nested, otherwise \"false\". Ignore all other characters. Reply with the complete function in a single fenced Go code block; any explanation belongs outside the block."
	buggyBalanced := "```go\npackage main\n\nfunc Balanced(s string) string {\n\treturn \"true\"\n}\n```"
	unformattedCorrect := "```go\npackage main\nfunc Balanced(s string) string {\nstack := []rune{}\nfor _, r := range s {\nswitch r {\ncase '(', '[', '{': stack = append(stack, r)\ncase ')', ']', '}':\nif len(stack)==0 { return \"false\" }\ntop := stack[len(stack)-1]\nstack = stack[:len(stack)-1]\nif (r==')'&&top!='(')||(r==']'&&top!='[')||(r=='}'&&top!='{') { return \"false\" }\n}\n}\nif len(stack)==0 { return \"true\" }\nreturn \"false\"\n}\n```"

	ctx := context.Background()
	for _, row := range []struct {
		id      string
		content string
		passed  bool
		class   string
	}{
		{"row-buggy", buggyBalanced, true, string(llm.ExerciseOutcomeCleanPass)},
		{"row-ok", unformattedCorrect, false, string(llm.ExerciseOutcomeQualityGateFailure)},
	} {
		if _, err := store.ExecContext(ctx,
			`INSERT INTO exercise_results (id, run_id, model, intent_class, complexity, prompt, content, quality, passed, result_class, latency_ms, created_at)
			 VALUES (?, 'run-321', 'test-model', 'CODING', 'moderate', ?, ?, 0.57, ?, ?, 10, datetime('now'))`,
			row.id, prompt, row.content, row.passed, row.class,
		); err != nil {
			t.Fatalf("insert %s: %v", row.id, err)
		}
	}

	res, err := RescoreExerciseResults(ctx, store, RescoreRequest{RunID: "run-321"})
	if err != nil {
		t.Fatalf("RescoreExerciseResults: %v", err)
	}
	if res.Updated != 2 {
		t.Fatalf("Updated = %d, want 2 (res=%+v)", res.Updated, res)
	}

	var buggyPassed, okPassed bool
	var buggyClass, okClass string
	var buggyQuality, okQuality float64
	if err := store.QueryRowContext(ctx, `SELECT quality, passed, result_class FROM exercise_results WHERE id = 'row-buggy'`).Scan(&buggyQuality, &buggyPassed, &buggyClass); err != nil {
		t.Fatalf("read row-buggy: %v", err)
	}
	if err := store.QueryRowContext(ctx, `SELECT quality, passed, result_class FROM exercise_results WHERE id = 'row-ok'`).Scan(&okQuality, &okPassed, &okClass); err != nil {
		t.Fatalf("read row-ok: %v", err)
	}
	if buggyPassed || buggyClass != string(llm.ExerciseOutcomeQualityGateFailure) {
		t.Errorf("row-buggy: passed=%v class=%q quality=%.3f, want false / quality_gate_failure", buggyPassed, buggyClass, buggyQuality)
	}
	if !okPassed || okClass != string(llm.ExerciseOutcomeCleanPass) {
		t.Errorf("row-ok: passed=%v class=%q quality=%.3f, want true / clean_pass", okPassed, okClass, okQuality)
	}
}
