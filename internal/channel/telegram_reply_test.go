package channel

import "testing"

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
