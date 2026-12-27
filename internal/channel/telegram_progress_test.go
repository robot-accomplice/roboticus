package channel

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type progressTestDoer func(*http.Request) (*http.Response, error)

func (f progressTestDoer) Do(req *http.Request) (*http.Response, error) { return f(req) }

func TestTelegramAdapter_ProgressMessageLifecycle(t *testing.T) {
	var methods []string
	var lastText string
	doer := progressTestDoer(func(r *http.Request) (*http.Response, error) {
		parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/"), "/")
		method := parts[len(parts)-1]
		methods = append(methods, method)
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if txt, ok := body["text"].(string); ok {
			lastText = txt
		}
		status := http.StatusOK
		respBody := `{"ok":true}`
		switch method {
		case "sendMessage":
			respBody = `{"ok":true,"result":{"message_id":4242}}`
		case "editMessageText":
			if lastText == "unchanged" {
				status = http.StatusBadRequest
				respBody = `{"ok":false,"description":"Bad Request: message is not modified"}`
			}
		case "deleteMessage":
			respBody = `{"ok":true}`
		default:
			status = http.StatusNotFound
		}
		return &http.Response{
			StatusCode: status,
			Body:       io.NopCloser(strings.NewReader(respBody)),
			Header:     make(http.Header),
		}, nil
	})

	adapter := &TelegramAdapter{
		cfg:    TelegramConfig{Token: "test-token"},
		client: doer,
	}

	ctx := context.Background()
	msgID, err := adapter.SendProgressMessage(ctx, "8086033392", "Exploring the codebase structure.")
	if err != nil {
		t.Fatalf("SendProgressMessage: %v", err)
	}
	if msgID != "4242" {
		t.Fatalf("msgID = %q, want 4242", msgID)
	}
	if err := adapter.EditProgressMessage(ctx, "8086033392", msgID, "Reviewing core packages."); err != nil {
		t.Fatalf("EditProgressMessage: %v", err)
	}
	if err := adapter.EditProgressMessage(ctx, "8086033392", msgID, "unchanged"); err != nil {
		t.Fatalf("EditProgressMessage not-modified must be idempotent, got: %v", err)
	}
	if err := adapter.DeleteProgressMessage(ctx, "8086033392", msgID); err != nil {
		t.Fatalf("DeleteProgressMessage: %v", err)
	}
	want := "sendMessage,editMessageText,editMessageText,deleteMessage"
	if got := strings.Join(methods, ","); got != want {
		t.Fatalf("methods = %q, want %q", got, want)
	}
}
