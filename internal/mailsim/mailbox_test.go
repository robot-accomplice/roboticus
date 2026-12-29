package mailsim

import (
	"os"
	"path/filepath"
	"testing"
)

const sampleFixture = `
[[inbox]]
from = "zack@example.com"
subject = "Board pack"
body = "Please review the board pack."

[[inbox]]
from = "Zack@Example.COM"
subject = "Follow up"
body = "Any update?"

[[failure]]
recipient = "greylist@example.com"
code = 450
step = "rcpt"

[[failure]]
recipient = "reject@example.com"
code = 550
step = "data"
`

func writeFixture(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "mail.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	return path
}

// A fixture is the only way an operator seeds a run, so loading must produce
// the inbox, the failure table and the sender list in one pass.
func TestLoadFixture(t *testing.T) {
	mb, err := LoadFixture(writeFixture(t, sampleFixture))
	if err != nil {
		t.Fatalf("LoadFixture: %v", err)
	}

	if got := mb.Search(true); len(got) != 2 {
		t.Fatalf("unseen search = %v, want both seeded messages", got)
	}
	msg, ok := mb.Fetch(1)
	if !ok || msg.From != "zack@example.com" || msg.Subject != "Board pack" {
		t.Fatalf("Fetch(1) = %+v ok=%v, want the first seeded message", msg, ok)
	}

	// Senders feeds allowed_senders, where a duplicate would be noise. The two
	// fixture entries differ only in case, so one address must come back.
	if got := mb.Senders(); len(got) != 1 || got[0] != "zack@example.com" {
		t.Fatalf("Senders() = %v, want one address folded by case", got)
	}
}

// A scripted failure is matched against the address the SMTP client sends in
// RCPT TO. Mail addresses compare without case anywhere else in the engine, so
// the lookup must not depend on how the operator typed the fixture.
func TestFailureLookupIgnoresCase(t *testing.T) {
	mb, err := LoadFixture(writeFixture(t, sampleFixture))
	if err != nil {
		t.Fatalf("LoadFixture: %v", err)
	}

	f, ok := mb.FailureFor("GreyList@Example.COM")
	if !ok || f.Code != 450 || f.Step != StepRcpt {
		t.Fatalf("FailureFor = %+v ok=%v, want 450 at the rcpt step", f, ok)
	}
	if _, ok := mb.FailureFor("nobody@example.com"); ok {
		t.Fatal("an address with no fixture entry must not be scripted to fail")
	}
}

// A fixture that names an impossible failure is an operator mistake. Accepting
// it would make the simulator report a success the real server never gives, so
// loading must refuse instead.
func TestLoadFixtureRejectsBadFailure(t *testing.T) {
	cases := map[string]string{
		"code outside the SMTP failure range": "[[failure]]\nrecipient=\"a@b.c\"\ncode=250\nstep=\"rcpt\"\n",
		"step the SMTP server never reaches":  "[[failure]]\nrecipient=\"a@b.c\"\ncode=550\nstep=\"quit\"\n",
		"no recipient to match":               "[[failure]]\nrecipient=\"\"\ncode=550\nstep=\"rcpt\"\n",
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadFixture(writeFixture(t, body)); err == nil {
				t.Fatal("LoadFixture accepted a fixture it cannot honour")
			}
		})
	}
}

// MarkSeen is what STORE +FLAGS (\Seen) does. Without it a poller would
// re-deliver the same message on every cycle, which is the defect the engine's
// SEARCH UNSEEN mode exists to avoid.
func TestMarkSeenRemovesFromUnseenSearch(t *testing.T) {
	mb := NewMailbox()
	first := mb.Inject("a@example.com", "one", "body")
	mb.Inject("b@example.com", "two", "body")

	mb.MarkSeen(first)

	unseen := mb.Search(true)
	if len(unseen) != 1 || unseen[0] != 2 {
		t.Fatalf("unseen = %v, want only the message that was not stored seen", unseen)
	}
	if all := mb.Search(false); len(all) != 2 {
		t.Fatalf("SEARCH ALL = %v, want both messages regardless of the seen flag", all)
	}
}

// The sent list is the evidence a test reads back after driving a send. It must
// hold what the SMTP server accepted, in order.
func TestRecordAndSent(t *testing.T) {
	mb := NewMailbox()
	mb.Record(Message{To: "first@example.com", Subject: "one"})
	mb.Record(Message{To: "second@example.com", Subject: "two"})

	sent := mb.Sent()
	if len(sent) != 2 || sent[0].To != "first@example.com" || sent[1].To != "second@example.com" {
		t.Fatalf("Sent() = %+v, want both messages oldest first", sent)
	}
}

// Reset clears the state of a run but keeps its script, so a test can re-use
// one simulator for a second scenario without re-declaring the failures.
func TestResetKeepsFailures(t *testing.T) {
	mb, err := LoadFixture(writeFixture(t, sampleFixture))
	if err != nil {
		t.Fatalf("LoadFixture: %v", err)
	}
	mb.Record(Message{To: "x@example.com"})

	mb.Reset()

	if got := mb.Search(false); len(got) != 0 {
		t.Fatalf("inbox after Reset = %v, want empty", got)
	}
	if got := mb.Sent(); len(got) != 0 {
		t.Fatalf("sent after Reset = %+v, want empty", got)
	}
	if _, ok := mb.FailureFor("reject@example.com"); !ok {
		t.Fatal("Reset must keep the scripted failures: they describe the run, not its state")
	}
}
