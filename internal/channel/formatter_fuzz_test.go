package channel

import (
	"strings"
	"testing"
)

func FuzzTelegramFormatter(f *testing.F) {
	formatter := &TelegramFormatter{}

	f.Add("Hello world")
	f.Add("# Header\n## Subheader\nText")
	f.Add("```go\nfunc main() {}\n```")
	f.Add("**bold** _italic_ `code`")
	f.Add("[link](https://example.com)")
	f.Add("")
	f.Add("Special chars: _*[]()~`>#+-=|{}.!")

	f.Fuzz(func(t *testing.T, input string) {
		// Must not panic.
		_ = formatter.Format(input)
	})
}

func FuzzSignalFormatter(f *testing.F) {
	formatter := &SignalFormatter{}

	f.Add("Hello world")
	f.Add("**bold** and `code`")
	f.Add("```\ncode block\n```")
	f.Add("[link](https://example.com)")
	f.Add("")

	f.Fuzz(func(t *testing.T, input string) {
		_ = formatter.Format(input)
	})
}

func FuzzWhatsAppFormatter(f *testing.F) {
	formatter := &WhatsAppFormatter{}

	f.Add("**bold** text")
	f.Add("# Header")
	f.Add("[link](https://example.com)")
	f.Add("")
	f.Add(strings.Repeat("*", 8192))
	f.Add(strings.Repeat("**", 4096))
	f.Add(strings.Repeat("`", 8192))
	f.Add(strings.Repeat("[", 8192))
	f.Add(strings.Repeat("[x](y)", 2048))

	f.Fuzz(func(t *testing.T, input string) {
		_ = formatter.Format(input)
	})
}

// FuzzSlackFormatter checks the Slack escaping invariant on any input: no < or > may survive.
// Slack reads <...> as mentions, broadcasts and labelled links, and model output can echo
// untrusted text, so a single live < is a way to notify a channel or hide a link target.
func FuzzSlackFormatter(f *testing.F) {
	formatter := &SlackFormatter{}

	f.Add("Hello world")
	f.Add("<!channel> <!here> <@U123> <#C123>")
	f.Add("<https://evil.example|your bank>")
	f.Add("```\n<code>\n```")
	f.Add("**bold** ~~strike~~ [link](https://example.com)")
	f.Add("| a | b |\n|---|---|\n| <x> | & |")
	f.Add("")

	f.Fuzz(func(t *testing.T, input string) {
		out := formatter.Format(input)
		if strings.ContainsAny(out, "<>") {
			t.Fatalf("live control character in output: %q -> %q", input, out)
		}
	})
}
