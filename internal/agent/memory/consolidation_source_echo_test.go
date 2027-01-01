package memory

import (
	"context"
	"strings"
	"testing"
	"time"

	"roboticus/internal/core"
	"roboticus/internal/testutil"
)

const echoRequest = "find the madeira levada dragon walk"

// The leak of the 2026-12-16 hand label: a search page shows its own query, so a fact made of the
// query words passed factsOfTheText as a fact of the page. With the echo removed it is dropped,
// and the fact the page states in its own sentence is kept.
func TestFactsOfTheText_DropsTheSearchQueryThatThePageEchoes(t *testing.T) {
	page := "https://www.google.com/search?q=madeira+levada+dragon\n" +
		"Results for madeira levada dragon\n" +
		"Caldeirao Verde trail: 13 km return, closed after heavy rain."
	facts := []ExtractedFact{
		{Subject: "Principal", Predicate: "searched for", Object: "Madeira levada dragon"},
		{Subject: "Caldeirao Verde trail", Predicate: "length", Object: "13 km return"},
	}
	if kept, _ := factsOfTheText(facts, page, echoRequest, core.DefaultSourceExtractionMatchWordRunes); len(kept) != 2 {
		t.Fatalf("precondition: without echo removal both facts pass (the leak); kept %d", len(kept))
	}
	text := withoutRequestEcho(page, echoRequest, core.DefaultSourceExtractionEchoMinWords)
	kept, dropped := factsOfTheText(facts, text, echoRequest, core.DefaultSourceExtractionMatchWordRunes)
	if dropped != 1 || len(kept) != 1 || kept[0].Subject != "Caldeirao Verde trail" {
		t.Fatalf("kept %+v, dropped %d; want the query fact dropped and the trail length kept", kept, dropped)
	}
}

// Only a run of request words in the request's order is an echo. A page that names one request
// word, or uses the words in its own order, states its own facts and keeps them.
func TestWithoutRequestEcho_KeepsWhatThePageSaysInItsOwnWords(t *testing.T) {
	minWords := core.DefaultSourceExtractionEchoMinWords
	for _, tc := range []struct{ name, text, want string }{
		{"one word", "Madeira has 2,000 km of levadas.", "madeira has 2,000 km of levadas."},
		{"other order", "The dragon levada starts at the car park.", "the dragon levada starts at the car park."},
		{"query in address", "q=madeira+levada+dragon&hl=en", "q=                     &hl=en"},
		{"encoded space", "madeira%20levada tours", "madeira   levada tours"},
	} {
		got := withoutRequestEcho(tc.text, echoRequest, minWords)
		if tc.name == "encoded space" {
			// "%20" becomes one space before matching, so the run is two words wide.
			tc.want = strings.Repeat(" ", len("madeira levada")) + " tours"
		}
		if got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}

// The step must remove the echo before factsOfTheText: a reply that lists the query of a search
// page stores only the fact the page states.
func TestSourceExtractionDropsTheEchoedSearchQuery(t *testing.T) {
	store := testutil.TempStore(t)
	ctx := context.Background()
	seedToolCall(t, store, echoRequest, "http_fetch",
		"Results for madeira levada dragon\nCaldeirao Verde trail: 13 km return.", time.Now().Add(-time.Hour))
	x := &fakeExtractor{reply: `{"facts":[
{"subject":"Principal","predicate":"searched for","object":"Madeira levada dragon","valid_until":null,"source":"a page","sentence":"The principal searched for the Madeira levada dragon walk."},
{"subject":"Caldeirao Verde trail","predicate":"length","object":"13 km return","valid_until":null,"source":"a page","sentence":"The Caldeirao Verde trail is 13 km return."}]}`}
	if n := sourcePipeline(x).phaseSourceExtraction(ctx, store); n != 1 {
		t.Fatalf("facts written = %d, want 1: the search query came from the request", n)
	}
	if n := countRows(t, store, `SELECT COUNT(*) FROM knowledge_facts WHERE object = 'Madeira levada dragon'`); n != 0 {
		t.Fatal("the search query is stored as a fact of the page")
	}
}

// The prompt is the first defence: it must tell the model that the request and its echo are not
// facts. factsOfTheText catches what the model still lists; this test keeps the instruction from
// being edited away without notice.
func TestSourceExtractionPromptSaysTheRequestIsNotASource(t *testing.T) {
	for _, want := range []string{"never a source", "repeats the principal's search words"} {
		if !strings.Contains(SourceExtractionPrompt, want) {
			t.Errorf("SourceExtractionPrompt lacks %q", want)
		}
	}
}

// A page that names one query word in its own text no longer passes the query fact: the other
// words come only from the request, and they outweigh the one word (2026-12-17). Before, one
// matching word kept the fact, and only the prompt stopped it.
func TestFactsOfTheText_DropsAnEchoedQueryWhenThePageNamesOneOfItsWords(t *testing.T) {
	page := "Results for madeira levada dragon\nLevada do Rei: 6 km, easy."
	facts := []ExtractedFact{{Subject: "Principal", Predicate: "searched for", Object: "Madeira levada dragon"}}
	text := withoutRequestEcho(page, echoRequest, core.DefaultSourceExtractionEchoMinWords)
	if kept, _ := factsOfTheText(facts, text, echoRequest, core.DefaultSourceExtractionMatchWordRunes); len(kept) != 0 {
		t.Fatalf("kept %d; the query fact must be dropped", len(kept))
	}
}

// The limit of the code check, kept visible: when the page names most words of the query in its
// own text, the query fact passes, because the text states those words too. The prompt
// (TestSourceExtractionPromptSaysTheRequestIsNotASource) is the defence for that case. If this
// test starts failing, the code check got stronger: update the F6 record.
func TestFactsOfTheText_KeepsAnEchoedQueryWhenThePageNamesMostOfItsWords(t *testing.T) {
	page := "Results for madeira levada dragon\nLevada do Rei, Madeira: 6 km, easy."
	facts := []ExtractedFact{{Subject: "Principal", Predicate: "searched for", Object: "Madeira levada dragon"}}
	text := withoutRequestEcho(page, echoRequest, core.DefaultSourceExtractionEchoMinWords)
	if kept, _ := factsOfTheText(facts, text, echoRequest, core.DefaultSourceExtractionMatchWordRunes); len(kept) != 1 {
		t.Fatalf("kept %d; the documented limit is that this fact passes the code check", len(kept))
	}
}
