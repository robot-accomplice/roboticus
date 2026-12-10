package llm

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// WHY THESE TESTS EXIST. A local llama.cpp server reuses its saved prompt only up to the first byte
// that differs from the previous request. On a live instance (2026-12-07) the first call of every new
// turn re-read the whole 14k-token prompt (llama.cpp log: lcp = 7622, f_keep = 0.541), but nothing
// in the engine recorded WHERE the new request first differed from the last one: the agent-side
// prefix check compares calls inside one turn only, and it sees the messages before the client
// rewrites them for the wire. These tests pin a recorder at the one point every request passes, the
// wire body sent to a local server, so a slow call names its cause from recorded bytes.

func wirePrefixEvents(obs *recordingObserver) []observerEvent {
	var out []observerEvent
	for _, e := range obs.events {
		if e.eventType == wirePrefixEventType {
			out = append(out, e)
		}
	}
	return out
}

func sendLocal(t *testing.T, client *Client, obs *recordingObserver, req *Request) {
	t.Helper()
	ctx := WithInferenceObserver(context.Background(), obs)
	if _, err := client.Complete(ctx, req); err != nil {
		t.Fatal(err)
	}
}

func wirePrefixClient(t *testing.T, url string) *Client {
	t.Helper()
	client, err := NewClientWithHTTP(&Provider{Name: "llama-cpp", URL: url, Format: FormatOpenAI, IsLocal: true},
		&sequencedHTTP{responses: []scriptedResponse{{status: 200, body: llamaOK}}})
	if err != nil {
		t.Fatal(err)
	}
	// The recorder keeps one entry per server for the whole process; start each run from none.
	forget := func() { wirePrefixMu.Lock(); delete(wirePrefixLast, client.chatURL()); wirePrefixMu.Unlock() }
	forget()
	t.Cleanup(forget)
	return client
}

// A new turn whose request changes a message ahead of the history must be recorded with the byte
// where it first differs and the text around that byte, because that is what the server re-reads from.
func TestWirePrefix_NamesWhereANewRequestFirstDiffers(t *testing.T) {
	client := wirePrefixClient(t, "http://wire-prefix-differs")
	obs := &recordingObserver{}
	sendLocal(t, client, obs, &Request{Messages: []Message{
		{Role: "system", Content: "You are an agent."},
		{Role: "user", Content: "first question"},
	}})
	sendLocal(t, client, obs, &Request{Messages: []Message{
		{Role: "system", Content: "You are an agent. Retrieved memory: TURN-TWO-FACT"},
		{Role: "user", Content: "first question"},
		{Role: "assistant", Content: "first answer"},
		{Role: "user", Content: "second question"},
	}})

	events := wirePrefixEvents(obs)
	if len(events) != 1 {
		t.Fatalf("want one prefix record (the first request has nothing to compare with), got %d", len(events))
	}
	d := events[0].details
	if d["append_only"] != false || d["diverged_message"] != 0 || d["diverged_role"] != "system" {
		t.Fatalf("the record must name message 0 (system) as the first change, got %v", d)
	}
	common, prevBytes := d["common_prefix_bytes"].(int), d["previous_bytes"].(int)
	if common <= 0 || common >= prevBytes {
		t.Fatalf("common prefix must stop inside the previous request: %d of %d", common, prevBytes)
	}
	if around, _ := d["around_new"].(string); !strings.Contains(around, "Retrieved memory") {
		t.Fatalf("the record must quote the new bytes at the change, got %q", around)
	}
}

// A request that only appends keeps the whole previous prompt: the record says so, and the server
// re-reads only the new part.
func TestWirePrefix_RecordsAnAppendOnlyRequest(t *testing.T) {
	client := wirePrefixClient(t, "http://wire-prefix-append")
	obs := &recordingObserver{}
	first := []Message{{Role: "system", Content: "You are an agent."}, {Role: "user", Content: "q1"}}
	sendLocal(t, client, obs, &Request{Messages: first})
	sendLocal(t, client, obs, &Request{Messages: append(append([]Message{}, first...),
		Message{Role: "assistant", Content: "a1"}, Message{Role: "user", Content: "q2"})})

	d := wirePrefixEvents(obs)[0].details
	if d["append_only"] != true || d["diverged_message"] != -1 {
		t.Fatalf("an appended request must be recorded as append-only, got %v", d)
	}
}

// Tool schemas render ahead of every message under a llama.cpp chat template, so a request that
// drops or changes its tools (a reflect call sends none) differs from the first token even when its
// messages match. The record must say so, or the message comparison reads as a cache hit.
func TestWirePrefix_RecordsAChangeOfTools(t *testing.T) {
	client := wirePrefixClient(t, "http://wire-prefix-tools")
	obs := &recordingObserver{}
	msgs := []Message{{Role: "system", Content: "You are an agent."}, {Role: "user", Content: "q1"}}
	sendLocal(t, client, obs, &Request{Messages: msgs, Tools: []ToolDef{{Type: "function", Function: ToolFuncDef{Name: "lookup", Description: "d", Parameters: json.RawMessage(`{"type":"object"}`)}}}})
	sendLocal(t, client, obs, &Request{Messages: msgs})

	d := wirePrefixEvents(obs)[0].details
	if d["tools_changed"] != true {
		t.Fatalf("a request without the previous request's tools must be recorded as tools_changed, got %v", d)
	}
}
