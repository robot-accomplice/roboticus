package db

import (
	"context"
	"reflect"
	"testing"

	"kopos/internal/mail"
)

// The store is what lets a reply thread after a restart, so a record must come
// back whole: a lost References entry breaks the thread in the other client.
func TestMailMessages_LatestWithReturnsTheNewestRecordWhole(t *testing.T) {
	store := openTestStore(t)
	tm := NewMailMessages(store)
	ctx := context.Background()

	older := mail.MessageRecord{MessageID: "<a@x>", ThreadID: "<a@x>", Direction: mail.DirectionInbound,
		Correspondent: "zack@kustum.ae", Subject: "Budget"}
	newer := mail.MessageRecord{MessageID: "<b@x>", ThreadID: "<a@x>", Direction: mail.DirectionOutbound,
		Correspondent: "zack@kustum.ae", InReplyTo: "<a@x>", References: []string{"<a@x>"}, Subject: "Re: Budget"}
	for _, r := range []mail.MessageRecord{older, newer} {
		if err := tm.RecordMessage(ctx, r); err != nil {
			t.Fatalf("RecordMessage: %v", err)
		}
	}

	got, ok, err := tm.LatestWith(ctx, "zack@kustum.ae")
	if err != nil || !ok {
		t.Fatalf("LatestWith = %v, %v", ok, err)
	}
	if !reflect.DeepEqual(got, newer) {
		t.Errorf("LatestWith = %+v\nwant          %+v", got, newer)
	}
	if _, ok, _ := tm.LatestWith(ctx, "nobody@kustum.ae"); ok {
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

	first := mail.MessageRecord{MessageID: "<a@x>", ThreadID: "<a@x>", Direction: mail.DirectionInbound, Correspondent: "zack@kustum.ae"}
	second := mail.MessageRecord{MessageID: "<b@x>", ThreadID: "<a@x>", Direction: mail.DirectionOutbound, Correspondent: "zack@kustum.ae"}
	for _, r := range []mail.MessageRecord{first, second, first} {
		if err := tm.RecordMessage(ctx, r); err != nil {
			t.Fatalf("RecordMessage: %v", err)
		}
	}
	got, _, _ := tm.LatestWith(ctx, "zack@kustum.ae")
	if got.MessageID != "<b@x>" {
		t.Errorf("LatestWith = %q, want <b@x>: a repeated old message became the newest", got.MessageID)
	}
}
