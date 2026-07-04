package channel

import "testing"

// containsBotMention is the fix for the operator's "the bots don't recognize when they
// are called by name" storm: address on the real @handle, NOT a display-name substring.
// These cases pin the two failure modes that caused the storm — talking ABOUT the bot
// must NOT trigger it, and a message to ANOTHER bot must NOT trigger this one.
func TestContainsBotMention(t *testing.T) {
	const handle = "neufreund_bot"
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"direct @mention", "@neufreund_bot are you there?", true},
		{"case-insensitive @mention", "hey @Neufreund_Bot say hi", true},
		{"mention mid-sentence", "please @neufreund_bot summarize", true},
		{"talking ABOUT the bot by display name does not match", "is Neufreund online?", false},
		{"bare handle without @ does not match", "neufreund_bot is cool", false},
		{"another bot's handle does not match", "@mentat_fh_bot say hello", false},
		{"prefix-of-handle does not match (boundary)", "@neufreund is not the bot", false},
		{"handle as a longer word does not match (trailing boundary)", "@neufreund_bot2 is different", false},
		{"email-like x@handle does not match (leading boundary)", "mail me at ops@neufreund_bot.example", false},
		{"empty handle never matches", "@ hello", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := containsBotMention(tc.text, handle)
			if tc.name == "empty handle never matches" {
				got = containsBotMention(tc.text, "")
			}
			if got != tc.want {
				t.Errorf("containsBotMention(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
}

// telegramInboundMetadata must set mentions_bot from a real @handle, and MentionFilter
// must prefer that explicit signal over the display-name substring (the false-positive
// source). Together they make the group gate address only when actually called by name.
func TestMentionsBotMetadataAndFilter(t *testing.T) {
	chat := &struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	}{ID: -100999, Type: "supergroup"}

	addressed := telegramInboundMetadata(&telegramMessagePayload{Chat: chat, Text: "@duncan_bot status?"}, 0, "duncan_bot")
	if v, _ := addressed["mentions_bot"].(bool); !v {
		t.Errorf("an @handle mention must set mentions_bot=true; got %v", addressed["mentions_bot"])
	}

	aboutIt := telegramInboundMetadata(&telegramMessagePayload{Chat: chat, Text: "I think Duncan is offline"}, 0, "duncan_bot")
	if _, present := aboutIt["mentions_bot"]; present {
		t.Errorf("talking about the bot by name must not set mentions_bot; got %v", aboutIt["mentions_bot"])
	}

	// MentionFilter prefers the explicit signal.
	f := &MentionFilter{BotName: "Duncan"}
	if !f.ShouldProcess(&InboundMessage{Content: "@duncan_bot go", Metadata: map[string]any{"mentions_bot": true}}) {
		t.Error("MentionFilter must pass when mentions_bot is true")
	}
	if f.ShouldProcess(&InboundMessage{Content: "Duncan is offline", Metadata: map[string]any{"mentions_bot": false}}) {
		t.Error("MentionFilter must NOT pass on a display-name substring when the explicit signal is false")
	}
	// Fallback for channels without the signal: substring still works.
	if !f.ShouldProcess(&InboundMessage{Content: "hey Duncan"}) {
		t.Error("MentionFilter must fall back to the name substring when no mentions_bot metadata is present")
	}
}
