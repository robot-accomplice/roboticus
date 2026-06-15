// Code organization: test file split by responsibility (~500-line cap).

package channel

import (
	"context"
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// telegram.go -- sendMessage fallback, Recv edge cases
// ---------------------------------------------------------------------------

func TestTelegramSendMessage_FallbackToPlain(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{
			{200, `{"ok":true}`},  // typing action
			{400, `{"ok":false}`}, // MarkdownV2 fails
			{200, `{"ok":true}`},  // plain text succeeds
		},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok"}, mock)
	err := a.Send(context.Background(), OutboundMessage{
		Content:     "test with *markdown*",
		RecipientID: "123",
	})
	if err != nil {
		t.Fatalf("send with fallback should succeed: %v", err)
	}
}

func TestTelegramSendMessage_FallbackToPlainUsesRawContent(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{
			{200, `{"ok":true}`},
			{400, `{"ok":false}`},
			{200, `{"ok":true}`},
		},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok"}, mock)
	err := a.Send(context.Background(), OutboundMessage{
		Content:     `Architecture \(draft\) \- compare \{code\}`,
		RecipientID: "123",
		Metadata: map[string]any{
			"raw_content": "Architecture (draft) - compare {code}",
		},
	})
	if err != nil {
		t.Fatalf("send with fallback should succeed: %v", err)
	}
	if len(mock.bodies) < 3 {
		t.Fatalf("expected typing, formatted send, and plain fallback bodies, got %d", len(mock.bodies))
	}
	plainBody := mock.bodies[2]
	if strings.Contains(plainBody, `\\(`) || strings.Contains(plainBody, `\\-`) || strings.Contains(plainBody, `\\{`) {
		t.Fatalf("plain fallback leaked MarkdownV2 escapes: %s", plainBody)
	}
	if !strings.Contains(plainBody, "Architecture (draft) - compare {code}") {
		t.Fatalf("plain fallback did not use raw content: %s", plainBody)
	}
}

func TestTelegramRecv_RateLimited429(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{{429, `{"ok":false}`}},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok"}, mock)
	msg, err := a.Recv(context.Background())
	if err != nil {
		t.Fatalf("rate limited should not error: %v", err)
	}
	if msg != nil {
		t.Fatal("rate limited should return nil")
	}
}

func TestTelegramRecv_NonOKStatusCode(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{{500, `{"ok":false}`}},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok"}, mock)
	_, err := a.Recv(context.Background())
	if err == nil {
		t.Fatal("500 should produce error")
	}
}

func TestTelegramRecv_OKFalseResponse(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{{200, `{"ok":false,"result":[]}`}},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok"}, mock)
	_, err := a.Recv(context.Background())
	if err == nil {
		t.Fatal("ok=false should produce error")
	}
}

func TestTelegramRecv_MultipleUpdatesBuffered(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{
			{200, `{
				"ok": true,
				"result": [
					{"update_id": 1, "message": {"message_id": 1, "from": {"id": 100}, "chat": {"id": 200}, "text": "msg1", "date": 1700000000}},
					{"update_id": 2, "message": {"message_id": 2, "from": {"id": 100}, "chat": {"id": 200}, "text": "msg2", "date": 1700000001}}
				]
			}`},
		},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok", AllowedChatIDs: []int64{200}}, mock)

	msg, _ := a.Recv(context.Background())
	if msg == nil || msg.Content != "msg1" {
		t.Fatal("expected msg1")
	}
	msg, _ = a.Recv(context.Background())
	if msg == nil || msg.Content != "msg2" {
		t.Fatal("expected msg2")
	}
}

func TestTelegramRecv_NoFromField(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{
			{200, `{"ok":true,"result":[{"update_id":1,"message":{"message_id":1,"chat":{"id":200},"text":"hello","date":1700000000}}]}`},
		},
	}
	a := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "tok", AllowedChatIDs: []int64{200}}, mock)
	msg, err := a.Recv(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if msg == nil {
		t.Fatal("expected message")
	}
	if msg.SenderID != "" {
		t.Errorf("SenderID = %q, want empty", msg.SenderID)
	}
}
