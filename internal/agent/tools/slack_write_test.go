package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"roboticus/internal/slackapi"
)

type fakeSlackWriter struct {
	calls    int
	text     string
	threadTS string
	err      error
}

func (f *fakeSlackWriter) PostMessage(_ context.Context, channel, text, threadTS string) (slackapi.Posted, error) {
	f.calls++
	f.text, f.threadTS = text, threadTS
	return slackapi.Posted{Channel: channel, TS: "9.9"}, f.err
}

func (f *fakeSlackWriter) AddReaction(context.Context, string, string, string) error {
	f.calls++
	return f.err
}

func (f *fakeSlackWriter) JoinConversation(_ context.Context, channel string) (slackapi.Conversation, error) {
	f.calls++
	return slackapi.Conversation{ID: channel}, f.err
}

func (f *fakeSlackWriter) OpenDM(context.Context, []string) (string, error) {
	f.calls++
	return "D7", f.err
}

// A post or a reaction speaks for the EA where other people see it. Without a person's approval
// (approvals disabled, or a path that skips the gate) the tool must refuse and call Slack zero times.
func TestSlackWriteTools_RefuseWithoutApprovalAndCallNothing(t *testing.T) {
	cases := map[string]string{
		ToolSlackPostMessage: `{"channel":"C1","text":"hi"}`,
		ToolSlackAddReaction: `{"channel":"C1","ts":"1.0","name":"eyes"}`,
	}
	for _, tctx := range []*Context{nil, {}} {
		f := &fakeSlackWriter{}
		for _, tool := range NewSlackWriteTools(f) {
			params, ok := cases[tool.Name()]
			if !ok {
				continue
			}
			res, err := tool.Execute(context.Background(), params, tctx)
			if err != nil || res.Outcome != OutcomeFailed || !strings.Contains(res.Output, "not approved") {
				t.Errorf("%s with %+v: res=%+v err=%v", tool.Name(), tctx, res, err)
			}
		}
		if f.calls != 0 {
			t.Fatalf("Slack was called %d times without approval", f.calls)
		}
	}
}

// The model can echo untrusted Slack text into a post. Unescaped, <!channel> would notify the
// whole channel as the EA. The post must reach Slack escaped, in the thread the model named.
func TestSlackPostMessage_EscapesTextAndKeepsThread(t *testing.T) {
	f := &fakeSlackWriter{}
	res, err := (&SlackPostMessageTool{f}).Execute(context.Background(), `{"channel":"C1","text":"<!channel> hi","thread_ts":"1.0"}`, approved)
	if err != nil || res.Outcome != OutcomeSuccess {
		t.Fatalf("res=%+v err=%v", res, err)
	}
	if strings.Contains(f.text, "<!channel>") || f.text != "&lt;!channel&gt; hi" {
		t.Fatalf("text sent = %q", f.text)
	}
	if f.threadTS != "1.0" {
		t.Fatalf("thread_ts = %q", f.threadTS)
	}
	// RCA: the ledger record must let an operator find the exact post in Slack.
	var rec slackWriteRecord
	if err := json.Unmarshal(res.Metadata, &rec); err != nil {
		t.Fatal(err)
	}
	if rec != (slackWriteRecord{Action: "post_message", Channel: "C1", TS: "9.9", ThreadTS: "1.0"}) {
		t.Fatalf("record = %+v", rec)
	}
}

// Jon's decision B: posts and reactions are Dangerous; join and open DM send nothing, so Caution.
// All four write Slack state, so none may be classed as a read that is replayed or labelled as
// third-party text.
func TestSlackWriteTools_RiskAndClass(t *testing.T) {
	want := map[string]RiskLevel{
		ToolSlackPostMessage: RiskDangerous, ToolSlackAddReaction: RiskDangerous,
		ToolSlackJoinChannel: RiskCaution, ToolSlackOpenDM: RiskCaution,
	}
	tools := NewSlackWriteTools(&fakeSlackWriter{})
	if len(tools) != len(want) {
		t.Fatalf("got %d tools, want %d", len(tools), len(want))
	}
	for _, tool := range tools {
		if tool.Risk() != want[tool.Name()] {
			t.Errorf("%s risk = %v, want %v", tool.Name(), tool.Risk(), want[tool.Name()])
		}
		if got := OperationClassForName(tool.Name()); got != OperationDataWrite {
			t.Errorf("%s class = %q, want %q", tool.Name(), got, OperationDataWrite)
		}
	}
}

func TestSlackOpenDM_BoundsUsers(t *testing.T) {
	f := &fakeSlackWriter{}
	tool := &SlackOpenDMTool{f}
	for _, p := range []string{`{"users":[]}`, `{"users":["1","2","3","4","5","6","7","8","9"]}`} {
		res, err := tool.Execute(context.Background(), p, nil)
		if err != nil || res.Outcome != OutcomeFailed {
			t.Errorf("%s: res=%+v err=%v", p, res, err)
		}
	}
	if f.calls != 0 {
		t.Fatal("out-of-range users reached Slack")
	}
	res, err := tool.Execute(context.Background(), `{"users":["U1"]}`, nil)
	if err != nil || res.Output != `{"channel":"D7"}` {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}

// A Slack refusal the model can act on (archived channel, bad emoji) must be a failed result, not a
// Go error that aborts the turn.
func TestSlackAddReaction_SlackRefusalIsAFailedResult(t *testing.T) {
	f := &fakeSlackWriter{err: &slackapi.APIError{Method: "reactions.add", Status: 200, Code: "invalid_name"}}
	res, err := (&SlackAddReactionTool{f}).Execute(context.Background(), `{"channel":"C1","ts":"1.0","name":":nope:"}`, approved)
	if err != nil || res.Outcome != OutcomeFailed {
		t.Fatalf("res=%+v err=%v", res, err)
	}
}
