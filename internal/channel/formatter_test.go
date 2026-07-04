package channel

import (
	"strings"
	"testing"

	"roboticus/internal/core"
)

func TestPreprocess(t *testing.T) {
	input := "[Delegated to agent-1] task done\n[Tool call] search\n---orchestration: begin\n\nSome text [3] here\n\n\n\nMore text"
	result := preprocess(input)

	if strings.Contains(result, "[Delegated") {
		t.Error("should strip delegation markers")
	}
	if strings.Contains(result, "[Tool call]") {
		t.Error("should strip tool call markers")
	}
	if strings.Contains(result, "---orchestration") {
		t.Error("should strip orchestration markers")
	}
	if strings.Contains(result, "[3]") {
		t.Error("should strip bracket citations")
	}
	if strings.Contains(result, "\n\n\n") {
		t.Error("should collapse multiple blank lines")
	}
}

func TestFormatFor_ReturnsCorrectFormatter(t *testing.T) {
	cases := map[string]string{
		"telegram": "telegram",
		"discord":  "discord",
		"whatsapp": "whatsapp",
		"signal":   "signal",
		"email":    "email",
		"unknown":  "web",
		"Telegram": "telegram",
	}
	for input, want := range cases {
		f := FormatFor(input)
		if f.Platform() != want {
			t.Errorf("FormatFor(%q).Platform() = %q, want %q", input, f.Platform(), want)
		}
	}
}

func TestTelegramFormatter_Headers(t *testing.T) {
	f := &TelegramFormatter{}
	result := f.Format("# Hello World")
	if !strings.Contains(result, "*") {
		t.Error("headers should be converted to bold")
	}
	if strings.Contains(result, "# ") {
		t.Error("header prefix should be removed")
	}
}

func TestTelegramFormatter_CodeBlock(t *testing.T) {
	f := &TelegramFormatter{}
	input := "Text before\n```go\nfunc main() {\n}\n```\nText after"
	result := f.Format(input)
	if !strings.Contains(result, "func main()") {
		t.Error("code block content should be preserved")
	}
}

func TestTelegramFormatter_TableWrappedInCodeBlock(t *testing.T) {
	f := &TelegramFormatter{}
	input := "Here is the data:\n\n| Name | Score |\n|------|-------|\n| Alice | 10 |\n| Bob | 20 |\n\nDone."
	result := f.Format(input)

	// Telegram MarkdownV2 has no table support: a table must be wrapped in a
	// triple-backtick code block so its | and - are not escaped into an
	// unreadable inline run and column alignment is preserved (monospace).
	if !strings.Contains(result, "```") {
		t.Fatalf("table should be wrapped in a code block, got:\n%s", result)
	}
	if strings.Contains(result, "\\|") {
		t.Errorf("table pipes must NOT be escaped (must be inside the code block), got:\n%s", result)
	}
	if !strings.Contains(result, "| Name | Score |") {
		t.Errorf("table header should be preserved verbatim, got:\n%s", result)
	}
	if !strings.Contains(result, "| Alice | 10 |") {
		t.Errorf("table data row should be preserved verbatim, got:\n%s", result)
	}
	if !strings.Contains(result, "Done") {
		t.Errorf("surrounding prose should remain, got:\n%s", result)
	}
}

func TestTelegramFormatter_PipeWithoutSeparatorNotTreatedAsTable(t *testing.T) {
	f := &TelegramFormatter{}
	// A lone pipe in prose (no separator row) must not be wrapped as a table; it
	// stays inline (and the pipe is escaped per MarkdownV2 rules).
	result := f.Format("Run a | b to pipe output.")
	if strings.Contains(result, "```") {
		t.Errorf("prose with an inline pipe must not become a code block, got:\n%s", result)
	}
}

func TestDiscordFormatter_PassThrough(t *testing.T) {
	f := &DiscordFormatter{}
	input := "**bold** _italic_ `code`"
	result := f.Format(input)
	if result != input {
		t.Errorf("discord should pass through markdown, got %q", result)
	}
}

func TestWhatsAppFormatter_TableWrappedInCodeBlock(t *testing.T) {
	f := &WhatsAppFormatter{}
	input := "Results:\n\n| Name | Score |\n|------|-------|\n| Alice | 10 |\n\nEnd."
	result := f.Format(input)
	if !strings.Contains(result, "```") {
		t.Fatalf("table should be wrapped in a monospace code block, got:\n%s", result)
	}
	if !strings.Contains(result, "| Name | Score |") || !strings.Contains(result, "| Alice | 10 |") {
		t.Errorf("table rows should be preserved verbatim, got:\n%s", result)
	}
}

func TestWhatsAppFormatter_Bold(t *testing.T) {
	f := &WhatsAppFormatter{}
	result := f.Format("**important** text")
	if strings.Contains(result, "**") {
		t.Error("** should be converted to *")
	}
	if !strings.Contains(result, "*important*") {
		t.Error("bold should use single asterisks")
	}
}

func TestWhatsAppFormatter_Links(t *testing.T) {
	f := &WhatsAppFormatter{}
	result := f.Format("Check [this](https://example.com) out")
	if strings.Contains(result, "[this]") {
		t.Error("link syntax should be removed")
	}
	if !strings.Contains(result, "https://example.com") {
		t.Error("URL should be preserved")
	}
}

func TestWhatsAppFormatter_UnmatchedBoldRemainsLiteral(t *testing.T) {
	f := &WhatsAppFormatter{}
	input := "prefix **dangling"
	result := f.Format(input)
	if result != input {
		t.Fatalf("unmatched bold delimiters should remain literal, got %q want %q", result, input)
	}
}

func TestWhatsAppFormatter_UnmatchedBackticksRemainLiteral(t *testing.T) {
	f := &WhatsAppFormatter{}
	input := "prefix `dangling"
	result := f.Format(input)
	if result != input {
		t.Fatalf("unmatched backticks should remain literal, got %q want %q", result, input)
	}
}

func TestSignalFormatter_StripsMarkdown(t *testing.T) {
	f := &SignalFormatter{}
	result := f.Format("**bold** and `code`")
	if strings.Contains(result, "**") || strings.Contains(result, "`") {
		t.Error("signal should strip all markdown")
	}
	// Rust parity: Signal prefixes with robot emoji.
	if !strings.HasPrefix(result, core.ChannelRobotPrefix) {
		t.Errorf("signal should prefix with robot emoji, got %q", result)
	}
}

func TestSignalFormatter_CodeBlockIndent(t *testing.T) {
	f := &SignalFormatter{}
	result := f.Format("text\n```\ncode line\n```\nmore text")
	if !strings.Contains(result, "  code line") {
		t.Error("code blocks should be indented with 2 spaces")
	}
}

func TestSignalFormatter_EmptyReturnsEmpty(t *testing.T) {
	f := &SignalFormatter{}
	result := f.Format("")
	if result != "" {
		t.Errorf("empty input should return empty, got %q", result)
	}
}

// A model name's intraword underscores (Q4_K_M) must stay LITERAL (escaped), not be
// consumed as italic delimiters — that mangled "Q4_K_M" into "Q4KM" on Telegram.
func TestTelegramFormatter_IntrawordUnderscoreStaysLiteral(t *testing.T) {
	f := FormatFor("telegram")
	result := f.Format("Model: Qwen2.5-7B-Instruct-Q4_K_M")
	if !strings.Contains(result, `Q4\_K\_M`) {
		t.Errorf("intraword underscores must be escaped literally, not italicized; got %q", result)
	}
	// Legit emphasis is unaffected: *word* still converts to Telegram italic _word_.
	if it := f.Format("This is *subtle* emphasis"); !strings.Contains(it, "_subtle_") {
		t.Errorf("legit italic regressed; got %q", it)
	}
}
