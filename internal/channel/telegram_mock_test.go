package channel

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type telegramMockHTTP struct {
	responses []mockResponse
	callIdx   int
	bodies    []string
	paths     []string
}

type mockResponse struct {
	status int
	body   string
}

func (m *telegramMockHTTP) Do(req *http.Request) (*http.Response, error) {
	if req != nil && req.Body != nil {
		body, _ := io.ReadAll(req.Body)
		m.bodies = append(m.bodies, string(body))
	}
	if req != nil && req.URL != nil {
		m.paths = append(m.paths, req.URL.Path)
	}
	if m.callIdx >= len(m.responses) {
		return &http.Response{
			StatusCode: 200,
			Body:       io.NopCloser(strings.NewReader(`{"ok":true,"result":[]}`)),
			Header:     make(http.Header),
		}, nil
	}
	r := m.responses[m.callIdx]
	m.callIdx++
	return &http.Response{
		StatusCode: r.status,
		Body:       io.NopCloser(strings.NewReader(r.body)),
		Header:     make(http.Header),
	}, nil
}

func TestTelegramAdapter_Send_WithMock(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{{200, `{"ok":true,"result":{"message_id":1}}`}},
	}
	adapter := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "test-token"}, mock)

	err := adapter.Send(context.Background(), OutboundMessage{
		Content:     "hello world",
		RecipientID: "12345",
	})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
}

func TestTelegramAdapter_Send_NonOK(t *testing.T) {
	// THREE 400s, because a single Send makes three HTTP calls and the mock serves a default 200
	// once its canned responses run out:
	//   1. sendChatAction  -- the best-effort "typing" indicator, fired before anything is sent
	//   2. postMessage     -- the MarkdownV2 attempt
	//   3. postMessage     -- the plain-text fallback, which sendMessage tries on ANY error
	//
	// With one canned response the fallback met that default 200 and Send returned nil, so this test
	// reported success for a message Telegram had rejected. That is a fixture artefact rather than a
	// product defect -- but it is precisely the artefact that let "may or may not error depending on
	// response parsing" stand in place of a contract.
	mock := &telegramMockHTTP{
		responses: []mockResponse{
			{400, `{"ok":false,"description":"Bad Request"}`},
			{400, `{"ok":false,"description":"Bad Request"}`},
			{400, `{"ok":false,"description":"Bad Request"}`},
		},
	}
	adapter := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "test-token"}, mock)

	// A 400 from Telegram must SURFACE as an error. The delivery queue decides whether to retry or
	// dead-letter from this return value, so a swallowed failure marks the message delivered and the
	// operator never learns it was rejected -- the silent-failure class this project treats as a
	// defect in its own right. "May or may not error depending on response parsing" was not a
	// contract; it was an unexamined outcome.
	err := adapter.Send(context.Background(), OutboundMessage{
		Content:     "hello",
		RecipientID: "12345",
	})

	if err == nil {
		t.Fatal("Telegram returned 400 Bad Request and Send reported success: the delivery queue will mark this message delivered")
	}
	if !strings.Contains(err.Error(), "Bad Request") && !strings.Contains(err.Error(), "400") {
		t.Errorf("the error does not carry what Telegram said (%q): an operator cannot tell a bad chat id from an auth failure", err)
	}
	// Pin the call count so the fixture's three-response assumption is visible. If Send stops
	// sending the typing indicator, or stops falling back to plain text, this says so instead of
	// silently consuming a different response and changing what the test proves.
	if got := len(mock.paths); got != 3 {
		t.Errorf("Send made %d HTTP call(s) (%v), want 3: the canned-response fixture above assumes that shape", got, mock.paths)
	}
}

func TestTelegramAdapter_Recv_WithMock(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{{200, `{
			"ok": true,
			"result": [{
				"update_id": 1,
				"message": {
					"message_id": 1,
					"from": {"id": 100, "first_name": "Test"},
					"chat": {"id": 200},
					"text": "hello bot",
					"date": 1700000000
				}
			}]
		}`}},
	}
	adapter := NewTelegramAdapterWithHTTP(TelegramConfig{
		Token:          "test-token",
		AllowedChatIDs: []int64{200},
	}, mock)

	msg, err := adapter.Recv(context.Background())
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	if msg == nil {
		t.Fatal("should receive a message")
	}
	if msg.Content != "hello bot" {
		t.Errorf("content = %q", msg.Content)
	}
	if msg.Platform != "telegram" {
		t.Errorf("platform = %s", msg.Platform)
	}
}

func TestTelegramAdapter_Recv_Empty(t *testing.T) {
	mock := &telegramMockHTTP{
		responses: []mockResponse{{200, `{"ok":true,"result":[]}`}},
	}
	adapter := NewTelegramAdapterWithHTTP(TelegramConfig{Token: "test-token"}, mock)

	msg, err := adapter.Recv(context.Background())
	if err != nil {
		t.Fatalf("recv: %v", err)
	}
	if msg != nil {
		t.Error("empty updates should return nil message")
	}
}
