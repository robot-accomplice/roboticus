package routes

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"kopos/internal/core"
)

type fixedRetriever string

func (f fixedRetriever) Retrieve(context.Context, string, string, int) string { return string(f) }

// WHY. The recall curve is the record the dreaming plan is judged by. Each evaluation must
// add exactly one point to it, under the instance directory, and say where it went.
func TestRecallEvaluation_ScoresAndAppendsOnePointToTheCurve(t *testing.T) {
	cfg := core.DefaultConfig()
	cfg.Database.Path = t.TempDir() + "/state.db"
	h := RecallEvaluation(fixedRetriever("production runs in eu-central-1"), &cfg)
	body := `{"cases":[{"id":"a","query":"q","expect":["eu-central-1"]},{"id":"b","query":"q","expect":["nope"]}]}`

	for range 2 {
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodPost, "/api/memory/recall-eval", strings.NewReader(body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body)
		}
		var out struct {
			Score struct{ Hits, Cases int } `json:"score"`
			RecordedTo string                `json:"recorded_to"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if out.Score.Hits != 1 || out.Score.Cases != 2 || out.RecordedTo != RecallCurvePath(&cfg) {
			t.Fatalf("unexpected response: %s", rec.Body)
		}
	}
	raw, err := os.ReadFile(RecallCurvePath(&cfg))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "\n"); n != 2 {
		t.Fatalf("want 2 points on the curve, got %d", n)
	}
}
