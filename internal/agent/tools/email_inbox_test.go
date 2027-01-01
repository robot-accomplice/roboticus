package tools

import (
	"context"
	"strings"
	"testing"

	"roboticus/internal/mail"
)

type fakeInbox struct {
	gotDays, gotLimit int
	msgs              []mail.RecentMessage
}

func (f *fakeInbox) ListRecent(_ context.Context, days, limit int) ([]mail.RecentMessage, error) {
	f.gotDays, f.gotLimit = days, limit
	return f.msgs, nil
}

func TestEmailInboxTool_DefaultsAndFormatting(t *testing.T) {
	fake := &fakeInbox{msgs: []mail.RecentMessage{
		{From: "alice@example.com", Subject: "Lunch?", Date: "Mon, 12 Jun", Body: "are you free"},
	}}
	tool := &EmailInboxTool{Reader: fake}

	// Explicit days, default limit.
	res, err := tool.Execute(context.Background(), `{"days":5}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if fake.gotDays != 5 {
		t.Fatalf("days = %d, want 5", fake.gotDays)
	}
	if fake.gotLimit != 25 {
		t.Fatalf("limit default = %d, want 25", fake.gotLimit)
	}
	for _, want := range []string{"alice@example.com", "Lunch?", "are you free", "last 5 days"} {
		if !strings.Contains(res.Output, want) {
			t.Fatalf("output missing %q:\n%s", want, res.Output)
		}
	}
}

func TestEmailInboxTool_EmptyParamsUseDefaults_AndLimitCap(t *testing.T) {
	fake := &fakeInbox{}
	tool := &EmailInboxTool{Reader: fake}
	if _, err := tool.Execute(context.Background(), "", nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if fake.gotDays != 10 {
		t.Fatalf("default days = %d, want 10", fake.gotDays)
	}

	if _, err := tool.Execute(context.Background(), `{"limit":9999}`, nil); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if fake.gotLimit != 100 {
		t.Fatalf("limit cap = %d, want 100", fake.gotLimit)
	}
}

func TestEmailInboxTool_NoReaderErrors(t *testing.T) {
	tool := &EmailInboxTool{}
	if _, err := tool.Execute(context.Background(), "", nil); err == nil {
		t.Fatal("expected error when inbox is not configured")
	}
}

func TestEmailInboxTool_NoMessages(t *testing.T) {
	tool := &EmailInboxTool{Reader: &fakeInbox{}}
	res, err := tool.Execute(context.Background(), `{"days":3}`, nil)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !strings.Contains(res.Output, "No emails found in the last 3 days") {
		t.Fatalf("unexpected empty output: %q", res.Output)
	}
}
