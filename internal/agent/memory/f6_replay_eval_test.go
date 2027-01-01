//go:build f6replay

// TestF6Replay runs the reply reader and factsOfTheText of this build over the replies a store
// already holds (source_extraction_log), with no model, and compares them with the rules before
// 2026-12-17: the one-word match and no keeping of cut replies. It prints every fact the new
// match drops that the old one kept, for a hand check. The old count must equal the facts the
// store wrote; that proves the replay reads the text and the request as the run did.
//
//	F6_STORE=/path/to/store-copy.db go test -count=1 -v -tags f6replay -run TestF6Replay ./internal/agent/memory/

package memory

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	"roboticus/internal/core"

	_ "modernc.org/sqlite"
)

func oldFactsOfTheText(facts []ExtractedFact, text, request string, minRunes int) (kept []ExtractedFact) {
	text, request = strings.ToLower(text), strings.ToLower(request)
	for _, f := range facts {
		words := factWords(f.Object, minRunes)
		if len(words) > 0 && !containsAny(text, words...) && containsAny(request, words...) {
			continue
		}
		kept = append(kept, f)
	}
	return kept
}

func TestF6Replay(t *testing.T) {
	db, err := sql.Open("sqlite", os.Getenv("F6_STORE"))
	if err != nil {
		t.Fatal(err)
	}
	rows, err := db.Query(`SELECT request, response FROM source_extraction_log WHERE status IN ('ok','unparsed')`)
	if err != nil {
		t.Fatal(err)
	}
	min, echo := core.DefaultSourceExtractionMatchWordRunes, core.DefaultSourceExtractionEchoMinWords
	var oldFacts, newFacts, cutRows, cutFacts, onlyOld int
	for rows.Next() {
		var req, resp string
		if err := rows.Scan(&req, &resp); err != nil {
			t.Fatal(err)
		}
		var body struct{ Messages []struct{ Content string } }
		if json.Unmarshal([]byte(req), &body) != nil || len(body.Messages) == 0 {
			t.Fatalf("request is not a chat body: %.80s", req)
		}
		user := body.Messages[len(body.Messages)-1].Content
		user = user[strings.LastIndex(user, "The principal asked: "):]
		request := strings.SplitN(strings.TrimPrefix(user, "The principal asked: "), "\n", 2)[0]
		var lines []string
		for _, l := range strings.Split(user, "\n") {
			if strings.HasPrefix(l, sourceLinePrefix) {
				lines = append(lines, strings.TrimPrefix(l, sourceLinePrefix))
			}
		}
		text := withoutRequestEcho(strings.Join(lines, "\n"), request, echo)
		if pf, _, parsed := ParseFactReply(resp); parsed {
			oldFacts += len(oldFactsOfTheText(pf, text, request, min))
		}
		nf, _, status, note := readFactReply(resp)
		if status != factStatusOK {
			continue
		}
		if note != "" {
			cutRows++
			cutFacts += len(nf)
		}
		kept, _ := factsOfTheText(nf, text, request, min)
		newFacts += len(kept)
		keptSet := map[string]bool{}
		for _, f := range kept {
			keptSet[f.Subject+"|"+f.Predicate+"|"+f.Object] = true
		}
		for _, f := range oldFactsOfTheText(nf, text, request, min) {
			if !keptSet[f.Subject+"|"+f.Predicate+"|"+f.Object] {
				onlyOld++
				fmt.Printf("NEWLY-DROPPED\t%s | %s | %s\tREQ: %.100s\n", f.Subject, f.Predicate, f.Object, request)
			}
		}
	}
	fmt.Printf("old_kept=%d new_kept=%d cut_rows=%d cut_facts=%d newly_dropped=%d\n", oldFacts, newFacts, cutRows, cutFacts, onlyOld)
}
