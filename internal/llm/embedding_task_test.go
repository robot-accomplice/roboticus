package llm

import "testing"

func TestTaskPrefix_NomicTasks(t *testing.T) {
	cases := map[EmbedTask]string{
		TaskSearchQuery:    "search_query: ",
		TaskSearchDocument: "search_document: ",
		TaskClassification: "classification: ",
		TaskClustering:     "clustering: ",
	}
	for task, want := range cases {
		if got := taskPrefix(task); got != want {
			t.Fatalf("taskPrefix(%v) = %q, want %q", task, got, want)
		}
	}
}

func TestApplyTaskPrefix_PrependsPerText(t *testing.T) {
	out := applyTaskPrefix(TaskSearchQuery, []string{"seat preference", "weather"})
	if out[0] != "search_query: seat preference" || out[1] != "search_query: weather" {
		t.Fatalf("unexpected prefixed texts: %#v", out)
	}
}
