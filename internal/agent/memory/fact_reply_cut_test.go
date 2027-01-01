package memory

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

const cutReply = `{"facts":[
 {"subject":"Return flight to Geneva","predicate":"departs at","object":"17:15 on 2026-12-12","valid_until":null,"source":"mail","sentence":"The return flight to Geneva departs at 17:15 on 2026-12-12."},
 {"subject":"Revolucion Cocktail Bar","predicate":"is located at","object":"R. do Sabao 82, Funchal","valid_until":null,"source":"web","sentence":"Revolucion Cocktail Bar is at R. do Sabao 82, Funchal."},
 {"subject":"Bacchus Bar","predicate":"is listed`

// A reply that stops at the reply cap keeps the facts it completed. Before 2026-12-17 the whole
// reply was unparsed, and 64 of 512 source chunks lost every fact. The note says why the row has
// facts but no whole reply, so the log shows the cut.
func TestReadFactReply_KeepsTheCompleteFactsOfACutReply(t *testing.T) {
	if _, _, parsed := ParseFactReply(cutReply); parsed {
		t.Fatal("precondition: a cut reply does not parse whole")
	}
	facts, strict, status, note := readFactReply(cutReply)
	if status != factStatusOK || strict || len(facts) != 2 || facts[1].Subject != "Revolucion Cocktail Bar" {
		t.Fatalf("status %q strict %v facts %+v; want ok, not strict, the 2 complete facts", status, strict, facts)
	}
	if !strings.Contains(note, "2 complete facts") {
		t.Fatalf("note %q must record the cut and the count kept", note)
	}
}

// A whole reply has no note, and a reply with no facts array is still unparsed: only a reply that
// began the array has complete facts to keep.
func TestReadFactReply_WholeAndUnparsedRepliesAreUnchanged(t *testing.T) {
	whole := `{"facts":[{"subject":"a","predicate":"b","object":"c","sentence":"a b c."}]}`
	if facts, strict, status, note := readFactReply(whole); status != factStatusOK || !strict || len(facts) != 1 || note != "" {
		t.Fatalf("whole reply: status %q strict %v facts %d note %q", status, strict, len(facts), note)
	}
	for _, in := range []string{"The principal flies home on Friday.", `{"fac`, `{"facts": "none"`} {
		if facts, _, status, _ := readFactReply(in); status != factStatusUnparsed || facts != nil {
			t.Fatalf("%q: status %q facts %v; want unparsed", in, status, facts)
		}
	}
}

// The leak the echo removal cannot see (2026-12-17 store copy): a long result names one word of
// the object somewhere, and the other words come only from the request. One matching word kept
// such a fact before; now the words from the request outweigh it.
func TestFactsOfTheText_DropsAFactWhoseWordsComeMostlyFromTheRequest(t *testing.T) {
	request := "should we do the tail of the dragon hike tomorrow"
	text := "Weather for Funchal: sunny, 22 C. Good day for a hike in the hills."
	facts := []ExtractedFact{
		{Subject: "Principal", Predicate: "is considering", Object: "the Tail of the Dragon hike"},
		{Subject: "Funchal", Predicate: "weather", Object: "sunny, 22 C, good for a hike"},
	}
	kept, dropped := factsOfTheText(facts, text, request, core.DefaultSourceExtractionMatchWordRunes)
	if dropped != 1 || len(kept) != 1 || kept[0].Subject != "Funchal" {
		t.Fatalf("kept %+v, dropped %d; want the hike plan dropped and the weather kept", kept, dropped)
	}
}

// A word in neither the text nor the request counts for neither side. A French mail states its
// facts in other words than an English request, and keeps them.
func TestFactsOfTheText_KeepsAFactInOtherWords(t *testing.T) {
	request := "when does my parcel arrive"
	text := "Votre colis sera livré jeudi entre 9h et 12h."
	facts := []ExtractedFact{{Subject: "Parcel", Predicate: "delivery", Object: "Thursday between 09:00 and 12:00"}}
	if kept, _ := factsOfTheText(facts, text, request, core.DefaultSourceExtractionMatchWordRunes); len(kept) != 1 {
		t.Fatal("a fact stated in other words than the request must be kept")
	}
}
