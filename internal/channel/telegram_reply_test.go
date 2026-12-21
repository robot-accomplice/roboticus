package channel

import (
	"context"
	"strings"
	"testing"
)

func TestTelegramBotIDFromToken(t *testing.T) {
	cases := map[string]int64{
		"123456789:AAExampleAuthSecret": 123456789,
		"  987:secret":                  987, // tolerant of surrounding space
		"":                              0,   // empty
		"nocolon":                       0,   // malformed
		"notanumber:secret":             0,   // non-numeric id
	}
	for token, want := range cases {
		if got := telegramBotIDFromToken(token); got != want {
			t.Errorf("telegramBotIDFromToken(%q) = %d, want %d", token, got, want)
		}
	}
}

// telegramInboundMetadata must mark reply_to_bot ONLY when the replied-to message
// was authored by this bot — the group addressability gate treats that as "addressed"
// (ReplyFilter), so a reply to another user must not set it, or the bot would answer
// group traffic it was not addressed in.
func TestTelegramInboundMetadata_ReplyToBot(t *testing.T) {
	const botID int64 = 555
	chat := &struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	}{ID: -100123, Type: "supergroup"}

	replyToBot := &telegramMessagePayload{From: &struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}{ID: botID}}
	replyToOther := &telegramMessagePayload{From: &struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
	}{ID: 999}}

	t.Run("reply to the bot marks reply_to_bot", func(t *testing.T) {
		md := telegramInboundMetadata(&telegramMessagePayload{Chat: chat, ReplyTo: replyToBot}, botID, "")
		if v, _ := md["reply_to_bot"].(bool); !v {
			t.Errorf("reply to the bot must set reply_to_bot=true; got %v", md["reply_to_bot"])
		}
		if g, _ := md["is_group"].(bool); !g {
			t.Error("supergroup must set is_group=true")
		}
	})

	t.Run("reply to another user does not mark reply_to_bot", func(t *testing.T) {
		md := telegramInboundMetadata(&telegramMessagePayload{Chat: chat, ReplyTo: replyToOther}, botID, "")
		if _, present := md["reply_to_bot"]; present {
			t.Errorf("a reply to another user must not set reply_to_bot; got %v", md["reply_to_bot"])
		}
	})

	t.Run("no reply does not mark reply_to_bot", func(t *testing.T) {
		md := telegramInboundMetadata(&telegramMessagePayload{Chat: chat}, botID, "")
		if _, present := md["reply_to_bot"]; present {
			t.Error("a non-reply must not set reply_to_bot")
		}
	})

	t.Run("unknown bot id never marks reply_to_bot", func(t *testing.T) {
		md := telegramInboundMetadata(&telegramMessagePayload{Chat: chat, ReplyTo: replyToBot}, 0, "")
		if _, present := md["reply_to_bot"]; present {
			t.Error("bot id 0 (unparseable token) must not set reply_to_bot")
		}
	})
}

func TestTelegramContentWithReplyContext(t *testing.T) {
	const botID int64 = 123456789

	t.Run("reply to bot message prepends quoted content", func(t *testing.T) {
		msg := &telegramMessagePayload{
			MessageID: 42,
			Chat: &struct {
				ID   int64  `json:"id"`
				Type string `json:"type"`
			}{ID: 999, Type: "private"},
			From: &struct {
				ID       int64  `json:"id"`
				Username string `json:"username"`
			}{ID: 555, Username: "jon"},
			Text: "Yes, do that.",
			ReplyTo: &telegramMessagePayload{
				MessageID: 41,
				From: &struct {
					ID       int64  `json:"id"`
					Username string `json:"username"`
				}{ID: botID, Username: "DuncanEA_bot"},
				Text: "Want me to set up a daily cron for Enterprise Integration Patterns?",
			},
		}
		got := telegramContentWithReplyContext(msg, botID)
		if !strings.Contains(got, "[Replying to your previous message:") {
			t.Errorf("expected reply-to-bot header, got %q", got)
		}
		if !strings.Contains(got, "Want me to set up a daily cron for Enterprise Integration Patterns?") {
			t.Errorf("expected replied-to message text, got %q", got)
		}
		if !strings.HasSuffix(got, "Yes, do that.") {
			t.Errorf("expected user reply text at end, got %q", got)
		}
	})

	t.Run("reply to another user labels username", func(t *testing.T) {
		msg := &telegramMessagePayload{
			Text: "Agreed",
			ReplyTo: &telegramMessagePayload{
				From: &struct {
					ID       int64  `json:"id"`
					Username string `json:"username"`
				}{ID: 777, Username: "alice"},
				Text: "Ship it at 5pm",
			},
		}
		got := telegramContentWithReplyContext(msg, botID)
		if !strings.Contains(got, "[Replying to @alice:") || !strings.Contains(got, "Ship it at 5pm") {
			t.Errorf("expected @alice quoted header, got %q", got)
		}
	})

	t.Run("inboundFromUpdate and ProcessWebhook both carry reply content and metadata", func(t *testing.T) {
		adapter := NewTelegramAdapter(TelegramConfig{
			Token:          "123456789:secret",
			AllowedChatIDs: []int64{999},
		})
		msg := &telegramMessagePayload{
			MessageID: 50,
			Chat: &struct {
				ID   int64  `json:"id"`
				Type string `json:"type"`
			}{ID: 999, Type: "private"},
			From: &struct {
				ID       int64  `json:"id"`
				Username string `json:"username"`
			}{ID: 555, Username: "jon"},
			Text: "Quiz me now",
			ReplyTo: &telegramMessagePayload{
				MessageID: 49,
				From: &struct {
					ID       int64  `json:"id"`
					Username string `json:"username"`
				}{ID: botID, Username: "DuncanEA_bot"},
				Text: "Ready for your review of Clean Architecture?",
			},
		}
		in, err := adapter.inboundFromUpdate(context.Background(), msg)
		if err != nil || in == nil {
			t.Fatalf("inboundFromUpdate: %v (msg=%v)", err, in)
		}
		if !strings.Contains(in.Content, "Ready for your review of Clean Architecture?") {
			t.Errorf("inboundFromUpdate dropped replied-to content: %q", in.Content)
		}
		if in.Metadata["reply_to_message_id"] != "49" || in.Metadata["reply_to_text"] != "Ready for your review of Clean Architecture?" {
			t.Errorf("unexpected reply metadata: %+v", in.Metadata)
		}

		webhookJSON := `{"update_id":1,"message":{"message_id":51,"chat":{"id":999,"type":"private"},"from":{"id":555,"username":"jon"},"text":"Quiz me now","reply_to_message":{"message_id":49,"from":{"id":123456789,"username":"DuncanEA_bot"},"text":"Ready for your review of Clean Architecture?"}}}`
		wh, err := adapter.ProcessWebhook([]byte(webhookJSON))
		if err != nil || wh == nil {
			t.Fatalf("ProcessWebhook: %v (msg=%v)", err, wh)
		}
		if !strings.Contains(wh.Content, "Ready for your review of Clean Architecture?") {
			t.Errorf("ProcessWebhook dropped replied-to content: %q", wh.Content)
		}
	})
}
