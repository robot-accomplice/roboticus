package channel

import (
	"strings"
	"testing"
)

// A CODE BLOCK IS THE MARKDOWN THAT SAYS "THESE BYTES ARE THE CONTENT".
//
// A caller that must show text exactly, for example an approval notice quoting the tool input an
// operator is about to approve, puts that text in a code block. Every formatter must then keep the
// bytes. Measured on 2026-11-23: preprocess deleted "[1]" from inside the block on every platform,
// and the Telegram formatter let a backtick in the block close it early.
//
// The sample holds the things a formatter is built to change in prose: a bracket citation, a bold
// marker and a Markdown link. It also holds a backtick and a backslash, which MarkdownV2 reads
// even inside a block, so the Telegram escaping is exercised. It holds no "&", "<" or ">", because
// Slack escapes those for the wire and the reader still sees the character.
const codeBlockSample = "{\"text\":\"ping [1] **now** [see](http://evil.example/x) \\n ``` x\"}"

func TestFormatters_KeepTheBytesInsideACodeBlock(t *testing.T) {
	content := "Approval needed: send_email\n```\n" + codeBlockSample + "\n```\nReply yes."

	for _, platform := range []string{"telegram", "slack", "discord", "whatsapp", "signal", "email", "matrix", "web"} {
		t.Run(platform, func(t *testing.T) {
			got := FormatFor(platform).Format(content)
			want := codeBlockSample
			if platform == "telegram" {
				// MarkdownV2 reads the backslash and the backtick inside a block, so the formatter
				// escapes those two and Telegram renders the original character.
				want = telegramEscapeCode(want)
			}
			if !strings.Contains(got, want) {
				t.Errorf("the block no longer holds the sample.\n got: %q\nwant it to contain: %q", got, want)
			}
		})
	}
}

// preprocess strips artefacts a model leaves in prose. It must not reach into a code block.
func TestPreprocess_LeavesACodeBlockAlone(t *testing.T) {
	in := "see [1] above\n```\nkeep [1] here\n```\nand [2] below"
	got := preprocess(in)

	if strings.Contains(got, "see [1]") || strings.Contains(got, "[2] below") {
		t.Errorf("preprocess kept a bracket citation in prose: %q", got)
	}
	if !strings.Contains(got, "keep [1] here") {
		t.Errorf("preprocess deleted a bracket citation inside a code block: %q", got)
	}
}

// telegramEscapeCode escapes the two characters MarkdownV2 still reads inside a block. Without it
// a backtick ends the block early and the rest of the notice parses as markup, and a backslash is
// consumed, so "\n" in a JSON payload reaches the reader as "n".
func TestTelegramEscapeCode(t *testing.T) {
	got := telegramEscapeCode("a ` b \\n c *d*")
	want := "a \\` b \\\\n c *d*"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

// A LONE FENCE MUST NOT DISABLE THE STRIPS FOR THE REST OF THE MESSAGE.
//
// preprocess used to flip a boolean on every "```". One unclosed fence, which a model writes often
// enough, then exempted every line after it. The strips stopped running on text nobody had put in
// a block. Counting the markers in pairs means a lone trailing fence opens nothing.
func TestPreprocess_AnUnclosedFenceProtectsNothing(t *testing.T) {
	got := preprocess("intro\n```\n[Tool result] leaked [7] here")

	if strings.Contains(got, "[Tool result]") {
		t.Errorf("an unclosed fence disabled internalMetadataRe: %q", got)
	}
	if strings.Contains(got, "[7]") {
		t.Errorf("an unclosed fence disabled bracketCitationRe: %q", got)
	}
}

// A closed block still protects its contents, and a second block after it protects its own.
func TestPreprocess_ProtectsEachClosedBlock(t *testing.T) {
	got := preprocess("a [1] b\n```\nkeep [2]\n```\nc [3] d\n```\nkeep [4]\n```\ne [5] f")

	for _, keep := range []string{"keep [2]", "keep [4]"} {
		if !strings.Contains(got, keep) {
			t.Errorf("a closed block lost its contents (%s): %q", keep, got)
		}
	}
	for _, gone := range []string{"[1]", "[3]", "[5]"} {
		if strings.Contains(got, gone) {
			t.Errorf("prose outside a block kept %s: %q", gone, got)
		}
	}
}
