package daemon

import (
	"roboticus/internal/db"
	"strings"
	"testing"
)

// pendingForRequester attaches an answer to the asker's OWN suspended turn.
//
// WHY IT MATTERS: the operator's chat can hold several conversations. If the filter matched on the
// operator instead of the requester, an operator's "yes" would decide whichever request happened to
// be first in the queue, including one a stranger made. That is the exact harm the gate exists to
// prevent.
func TestPendingForRequester_MatchesPlatformAndSender(t *testing.T) {
	rows := []db.ApprovalRow{
		{ID: "a", RequesterSenderID: "123", RequesterPlatform: "telegram"},
		{ID: "b", RequesterSenderID: "123", RequesterPlatform: "slack"},    // same id, other platform
		{ID: "c", RequesterSenderID: "999", RequesterPlatform: "telegram"}, // other person
		{ID: "d", RequesterSenderID: "", RequesterPlatform: ""},            // unknown requester
	}
	got := pendingForRequester(rows, "telegram", "123")
	if len(got) != 1 || got[0].ID != "a" {
		t.Fatalf("got %+v, want only row a", got)
	}
}

// An id with no platform is UNKNOWN, never "probably this person". A row that predates the
// requester columns must not be decided by whoever says yes next.
func TestPendingForRequester_IgnoresUnknownRequester(t *testing.T) {
	rows := []db.ApprovalRow{{ID: "old", RequesterSenderID: "", RequesterPlatform: ""}}
	if got := pendingForRequester(rows, "telegram", ""); len(got) != 0 {
		t.Fatalf("an empty sender matched an unknown requester: %+v", got)
	}
}

// The qualifier match is EXACT. A substring match would let "yes write" decide write_file, and an
// operator who meant one tool would run another.
func TestPendingNamedBy_MatchesTheWholeToolName(t *testing.T) {
	rows := []db.ApprovalRow{
		{ID: "a", ToolName: "write_file"},
		{ID: "b", ToolName: "send_email"},
	}
	if got := pendingNamedBy(rows, "SEND_EMAIL"); len(got) != 1 || got[0].ID != "b" {
		t.Fatalf("case-insensitive exact match failed: %+v", got)
	}
	if got := pendingNamedBy(rows, "write"); len(got) != 0 {
		t.Fatalf("a partial name decided a call: %+v", got)
	}
	if got := pendingNamedBy(rows, "to the shop"); len(got) != 0 {
		t.Fatalf("ordinary prose decided a call: %+v", got)
	}
}

// The ambiguous reply must TEACH the answer it asks for, and it must ask for the REQUEST ID.
//
// WHY THE ID. Two waiting rows can carry the same tool name, so a tool name does not always select
// one row and the reader would be asked this same question again. The id always selects one. It is
// also the token approvalNoticeText prints, so the operator learns one way to name a request and
// not two.
func TestAmbiguousApprovalReply_AsksForTheRequestID(t *testing.T) {
	text := ambiguousApprovalReply([]db.ApprovalRow{
		{ID: "ap-1", ToolName: "send_email", ToolInput: `{"to":"a@b.c"}`},
		{ID: "ap-2", ToolName: "write_file", ToolInput: `{"path":"/tmp/x"}`},
	})
	// Each row is named by tool AND id, so the reader can tell the two apart and then quote one.
	for _, want := range []string{"send_email", "write_file", "ap-1", "ap-2", "yes ap-1"} {
		if !strings.Contains(text, want) {
			t.Errorf("reply %q does not contain %q", text, want)
		}
	}
	if strings.Contains(text, "yes send_email") {
		t.Errorf("reply still teaches the tool name as the answer: %q", text)
	}
}

// AN OPERATOR WITH TWO OF THEIR OWN PENDING ROWS, ANSWERING WITH AN ID, DECIDES THAT ROW.
//
// This covers a regression the id change would otherwise have introduced. ambiguousApprovalReply
// asks for the id, so the operator answers "yes <id>" about their OWN queue. The qualifier branch
// then had to match on something: a tool-name match alone returns zero rows, the handler returns ""
// and the message falls through to the model in silence. The operator answers the question they
// were asked and nothing happens.
func TestPendingWithID_SelectsFromTheRequestersOwnQueue(t *testing.T) {
	mine := []db.ApprovalRow{
		{ID: "ap-1", ToolName: "send_email"},
		{ID: "ap-2", ToolName: "send_email"},
	}
	// The id selects one row even though the tool name selects both.
	if got := pendingWithID(mine, "AP-2"); len(got) != 1 || got[0].ID != "ap-2" {
		t.Fatalf("the request id did not select one of the requester's own rows: %+v", got)
	}
	if got := pendingNamedBy(mine, "ap-2"); len(got) != 0 {
		t.Fatalf("a tool-name match answered an id qualifier: %+v", got)
	}
}

// An operator deciding SOMEBODY ELSE'S request must name it by its request id.
//
// WHY THE ID AND NOT THE TOOL NAME: a tool name is not unique over time. The operator reads a
// notice, that request is decided or times out, a new request for the same tool arrives, and a
// late "yes slack_post_message" then runs a call the operator never read. An id names one row for
// ever, so the late answer matches nothing.
func TestPendingWithID_MatchesTheWholeID(t *testing.T) {
	rows := []db.ApprovalRow{
		{ID: "sess-a:call-1", ToolName: "slack_post_message"},
		{ID: "sess-b:call-2", ToolName: "slack_post_message"},
	}
	got := pendingWithID(rows, " SESS-B:CALL-2 ")
	if len(got) != 1 || got[0].ID != "sess-b:call-2" {
		t.Fatalf("got %+v, want only sess-b:call-2", got)
	}
	if got := pendingWithID(rows, "sess-b"); len(got) != 0 {
		t.Fatalf("a prefix decided a call: %+v", got)
	}
	if got := pendingWithID(rows, "slack_post_message"); len(got) != 0 {
		t.Fatalf("a tool name decided a stranger's call: %+v", got)
	}
}

// The reader never sees a request id, so the ambiguity reply must teach the short code it prints.
// A reply that taught the id would teach an answer no one can type.
func TestAmbiguousApprovalReply_TeachesTheShortCode(t *testing.T) {
	rows := []db.ApprovalRow{
		{ID: "sess-a:ab12cd34", ToolName: "channel_send", ToolInput: `{"platform":"telegram","text":"one"}`},
		{ID: "sess-a:ef56ab78", ToolName: "channel_send", ToolInput: `{"platform":"telegram","text":"two"}`},
	}
	text := ambiguousApprovalReply(rows)
	for _, want := range []string{"ab12", "ef56", "Text: one", "Text: two", `yes ab12`} {
		if !strings.Contains(text, want) {
			t.Errorf("reply %q does not contain %q", text, want)
		}
	}
	for _, unwanted := range []string{"sess-a:ab12cd34", "{", `"platform"`, "request id"} {
		if strings.Contains(text, unwanted) {
			t.Errorf("reply %q still contains %q", text, unwanted)
		}
	}
}

// The short code selects one row, and the whole id keeps working for the API path. A code that
// matches two rows selects nothing: deciding the wrong call is the harm the gate prevents.
func TestPendingWithHandle(t *testing.T) {
	rows := []db.ApprovalRow{
		{ID: "sess-a:ab12cd34", ToolName: "channel_send"},
		{ID: "sess-a:ef56ab78", ToolName: "slack_post_message"},
	}
	if got := pendingWithHandle(rows, " AB12 "); len(got) != 1 || got[0].ID != "sess-a:ab12cd34" {
		t.Fatalf("short code: got %+v, want sess-a:ab12cd34", got)
	}
	if got := pendingWithHandle(rows, "sess-a:ef56ab78"); len(got) != 1 || got[0].ID != "sess-a:ef56ab78" {
		t.Fatalf("whole id: got %+v, want sess-a:ef56ab78", got)
	}
	if got := pendingWithHandle(rows, "sess-a"); len(got) != 0 {
		t.Fatalf("a session prefix decided a call: %+v", got)
	}
	if got := pendingWithHandle(rows, "zzzz"); len(got) != 0 {
		t.Fatalf("an unknown code decided a call: %+v", got)
	}
}

// Two calls whose ids share their first four characters must still get separate codes.
func TestApprovalHandles_GrowUntilUnique(t *testing.T) {
	rows := []db.ApprovalRow{{ID: "s:ab12cd34"}, {ID: "s:ab12ef56"}}
	handles := approvalHandles(rows)
	if handles["s:ab12cd34"] == handles["s:ab12ef56"] {
		t.Fatalf("two calls share the code %q", handles["s:ab12cd34"])
	}
}
