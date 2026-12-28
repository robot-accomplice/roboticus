package db

import (
	"context"
	"reflect"
	"testing"
)

// The store is what lets a reply thread after a restart, so a record must come
// back whole: a lost References entry breaks the thread in the other client.
func TestMailMessages_LatestWithReturnsTheNewestRecordWhole(t *testing.T) {
	store := openTestStore(t)
	tm := NewMailMessages(store)
	ctx := context.Background()

	older := MailMessageRow{MessageID: "<a@x>", ThreadID: "<a@x>", Direction: "inbound",
		Correspondent: "zack@example.com", Subject: "Budget"}
	newer := MailMessageRow{MessageID: "<b@x>", ThreadID: "<a@x>", Direction: "outbound",
		Correspondent: "zack@example.com", InReplyTo: "<a@x>", References: []string{"<a@x>"}, Subject: "Re: Budget"}
	for _, r := range []MailMessageRow{older, newer} {
		if err := tm.RecordMessage(ctx, r); err != nil {
			t.Fatalf("RecordMessage: %v", err)
		}
	}

	got, ok, err := tm.LatestWith(ctx, "zack@example.com")
	if err != nil || !ok {
		t.Fatalf("LatestWith = %v, %v", ok, err)
	}
	if !reflect.DeepEqual(got, newer) {
		t.Errorf("LatestWith = %+v\nwant          %+v", got, newer)
	}
	if _, ok, _ := tm.LatestWith(ctx, "nobody@example.com"); ok {
		t.Error("LatestWith found a record for a correspondent with no mail")
	}
}

// A poll can see the same message twice (a restart before STORE \Seen, or an
// "all" search). The second sight must not move the message to "newest", or a
// re-read old message would steer the next reply.
func TestMailMessages_ARepeatedMessageIDKeepsTheFirstRecord(t *testing.T) {
	store := openTestStore(t)
	tm := NewMailMessages(store)
	ctx := context.Background()

	first := MailMessageRow{MessageID: "<a@x>", ThreadID: "<a@x>", Direction: "inbound", Correspondent: "zack@example.com"}
	second := MailMessageRow{MessageID: "<b@x>", ThreadID: "<a@x>", Direction: "outbound", Correspondent: "zack@example.com"}
	for _, r := range []MailMessageRow{first, second, first} {
		if err := tm.RecordMessage(ctx, r); err != nil {
			t.Fatalf("RecordMessage: %v", err)
		}
	}
	got, _, _ := tm.LatestWith(ctx, "zack@example.com")
	if got.MessageID != "<b@x>" {
		t.Errorf("LatestWith = %q, want <b@x>: a repeated old message became the newest", got.MessageID)
	}
}

// Each mailbox threads on its own. A reply from the "work" account must not take its
// In-Reply-To from a message the primary account saw, or the other party's client
// threads a reply under a message that was never sent to that address. One message
// can reach two accounts (a Cc to both), so each account keeps its own copy of it.
func TestMailMessages_ForAccountKeepsEachMailboxApart(t *testing.T) {
	store := openTestStore(t)
	primary := NewMailMessages(store)
	work := primary.ForAccount("work")
	ctx := context.Background()

	shared := MailMessageRow{MessageID: "<cc@x>", ThreadID: "<cc@x>", Direction: "inbound", Correspondent: "zack@example.com"}
	if err := primary.RecordMessage(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := work.LatestWith(ctx, "zack@example.com"); ok {
		t.Fatal("the work account saw a message that only the primary account recorded")
	}
	if err := work.RecordMessage(ctx, shared); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := work.LatestWith(ctx, "zack@example.com"); !ok || got.MessageID != "<cc@x>" {
		t.Fatalf("work LatestWith = %+v, %v: a Message-ID the primary holds was dropped for the work account", got, ok)
	}

	reply := MailMessageRow{MessageID: "<w@x>", ThreadID: "<cc@x>", Direction: "outbound", Correspondent: "zack@example.com", InReplyTo: "<cc@x>"}
	if err := work.RecordMessage(ctx, reply); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*MailMessages{primary, primary.ForAccount(""), primary.ForAccount("default")} {
		if got, _, _ := s.LatestWith(ctx, "zack@example.com"); got.MessageID != "<cc@x>" {
			t.Errorf("primary LatestWith = %q, want <cc@x>: the work reply leaked into the primary thread", got.MessageID)
		}
	}
}
