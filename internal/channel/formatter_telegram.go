// Code organization: part of package channel, split from formatter.go (~500-line cap).
package channel

import (
	"strings"
	"unicode"
)

// isTelegramWordChar reports whether r is a word character (letter or digit). An
// underscore flanked by word characters on BOTH sides is intraword (e.g. the model
// name Qwen2.5-7B-Q4_K_M), which CommonMark treats as a literal underscore, NOT
// emphasis — so the inline parser must not consume it as an italic delimiter.
func isTelegramWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r)
}

// --- Telegram Formatter ---

// TelegramFormatter converts Markdown to Telegram MarkdownV2.
// It parses inline formatting (bold, italic, strikethrough, code, links,
// blockquotes) character-by-character, converting Markdown constructs to
// their MarkdownV2 equivalents while escaping all other special characters.
type TelegramFormatter struct{}

func (f *TelegramFormatter) Platform() string { return "telegram" }

// telegramSpecialChars contains all characters that must be escaped in
// Telegram MarkdownV2 text segments (outside of formatting delimiters).
// Backslash is MarkdownV2's own escape character, so an unescaped '\' in
// plain text (such as a Windows path C:\code\roboticus) is consumed by
// Telegram as an escape prefix and disappears from the rendered message.
const telegramSpecialChars = `_*[]()~` + "`>#+-.=|{}!\\"

// telegramEscapeCode escapes the two characters MarkdownV2 still reads inside a
// pre or code block: the backtick, which would close the block early, and the
// backslash, which would be consumed as an escape and vanish.
//
// WHY A CODE BLOCK MUST STILL BE ESCAPED. The formatter emits the line verbatim,
// so before this the escaping was left to nobody. A "```" inside an approval
// notice's quoted tool input ended the block and let the rest parse as markup,
// and a "\n" inside a JSON payload rendered as "n". Both alter what the reader
// sees. An approval notice is read to decide whether a call may run, so the bytes
// in it must be the bytes that run.
func telegramEscapeCode(text string) string {
	var b strings.Builder
	b.Grow(len(text) + 8)
	for _, ch := range text {
		if ch == '`' || ch == '\\' {
			b.WriteByte('\\')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func telegramEscapeText(text string) string {
	var b strings.Builder
	b.Grow(len(text) * 2)
	for _, ch := range text {
		if strings.ContainsRune(telegramSpecialChars, ch) {
			b.WriteByte('\\')
		}
		b.WriteRune(ch)
	}
	return b.String()
}

func (f *TelegramFormatter) Format(content string) string {
	content = preprocess(content)

	var out []string
	inFence := false

	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)

		// Code fence boundaries.
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				out = append(out, "```")
				inFence = false
			} else {
				// Preserve language hint.
				out = append(out, trimmed)
				inFence = true
			}
			continue
		}
		if inFence {
			// Inside a code block: no Markdown conversion. The backtick and the
			// backslash are still escaped, so the block cannot be closed early and
			// no character is silently dropped. See telegramEscapeCode.
			out = append(out, telegramEscapeCode(line))
			continue
		}

		// Markdown table → wrap verbatim in a code block. Telegram MarkdownV2 has
		// no table support, so an un-wrapped table's | and - get escaped into an
		// unreadable inline run; a monospace code block preserves column alignment.
		if end := tableBlockEnd(lines, i); end > i {
			out = append(out, "```")
			for _, t := range lines[i:end] {
				out = append(out, telegramEscapeCode(strings.TrimRight(t, " \t")))
			}
			out = append(out, "```")
			i = end - 1
			continue
		}

		out = append(out, telegramConvertLine(trimmed))
	}

	// Close unclosed fence.
	if inFence {
		out = append(out, "```")
	}

	return strings.TrimSpace(strings.Join(out, "\n"))
}

// telegramConvertLine converts a single line of Markdown to Telegram MarkdownV2.
// Handles: **bold** → *bold*, *italic* → _italic_, ~~strike~~ → ~strike~,
// `code` → `code`, [text](url) → [text](url), > blockquotes, # headers → bold.
func telegramConvertLine(line string) string {
	// Headers → bold.
	if rest, ok := strings.CutPrefix(line, "### "); ok {
		return "*" + telegramEscapeText(strings.TrimSpace(rest)) + "*"
	}
	if rest, ok := strings.CutPrefix(line, "## "); ok {
		return "*" + telegramEscapeText(strings.TrimSpace(rest)) + "*"
	}
	if rest, ok := strings.CutPrefix(line, "# "); ok {
		return "*" + telegramEscapeText(strings.TrimSpace(rest)) + "*"
	}

	// Blockquote: > text → >text (Telegram MarkdownV2 blockquote).
	if rest, ok := strings.CutPrefix(line, "> "); ok {
		return ">" + telegramConvertInline(rest)
	}
	if line == ">" {
		return ">"
	}

	// List item: "- text" or "* text" (the trailing space distinguishes a list marker
	// from bold/italic "*", which has no following space) → a bullet glyph. Telegram
	// DOES render bullets; previously the marker fell through to inline conversion,
	// which escaped the leading "-"/"*" to a literal "\-" (the operator's /status
	// report of stray dashes). "•" (U+2022) is not a MarkdownV2 special char, so it
	// needs no escaping.
	if rest, ok := strings.CutPrefix(line, "- "); ok {
		return "• " + telegramConvertInline(rest)
	}
	if rest, ok := strings.CutPrefix(line, "* "); ok {
		return "• " + telegramConvertInline(rest)
	}

	return telegramConvertInline(line)
}

// telegramConvertInline parses inline Markdown formatting and converts to
// Telegram MarkdownV2, escaping plain text segments. This is a character-
// level parser that handles nested/overlapping formatting correctly.
func telegramConvertInline(text string) string {
	chars := []rune(text)
	n := len(chars)
	var b strings.Builder
	b.Grow(n * 2)
	i := 0

	for i < n {
		// Inline code: `code`
		// CommonMark treats backslashes as literal inside inline code spans, so scan
		// for the closing backtick literally (not skipping `\`), then escape `\` and `` ` ``
		// per Telegram MarkdownV2's rule for code entities.
		if chars[i] == '`' && i+1 < n {
			if end, ok := findClosingLiteral(chars, i+1, '`'); ok {
				b.WriteByte('`')
				b.WriteString(telegramEscapeCode(string(chars[i+1 : end])))
				b.WriteByte('`')
				i = end + 1
				continue
			}
		}

		// Bold: **text** → *text*
		if i+1 < n && chars[i] == '*' && chars[i+1] == '*' {
			if end, ok := findDoubleClosing(chars, i+2, '*'); ok {
				inner := string(chars[i+2 : end])
				b.WriteByte('*')
				b.WriteString(telegramEscapeText(inner))
				b.WriteByte('*')
				i = end + 2
				continue
			}
		}

		// Strikethrough: ~~text~~ → ~text~
		if i+1 < n && chars[i] == '~' && chars[i+1] == '~' {
			if end, ok := findDoubleClosing(chars, i+2, '~'); ok {
				inner := string(chars[i+2 : end])
				b.WriteByte('~')
				b.WriteString(telegramEscapeText(inner))
				b.WriteByte('~')
				i = end + 2
				continue
			}
		}

		// Single-tilde strikethrough: ~text~ (some LLMs emit this).
		if chars[i] == '~' && (i == 0 || chars[i-1] != '~') && i+1 < n && chars[i+1] != '~' {
			if end, ok := findClosingNotDoubled(chars, i+1, '~'); ok {
				inner := string(chars[i+1 : end])
				b.WriteByte('~')
				b.WriteString(telegramEscapeText(inner))
				b.WriteByte('~')
				i = end + 1
				continue
			}
		}

		// Italic: *text* (single asterisk) → _text_
		if chars[i] == '*' && (i == 0 || chars[i-1] != '*') && i+1 < n && chars[i+1] != '*' {
			if end, ok := findClosingNotDoubled(chars, i+1, '*'); ok {
				inner := string(chars[i+1 : end])
				b.WriteByte('_')
				b.WriteString(telegramEscapeText(inner))
				b.WriteByte('_')
				i = end + 1
				continue
			}
		}

		// Italic: __text__ → _text_
		if i+1 < n && chars[i] == '_' && chars[i+1] == '_' {
			if end, ok := findDoubleClosing(chars, i+2, '_'); ok {
				inner := string(chars[i+2 : end])
				b.WriteByte('_')
				b.WriteString(telegramEscapeText(inner))
				b.WriteByte('_')
				i = end + 2
				continue
			}
		}

		// Italic: _text_ (single underscores). CommonMark: an underscore flanked by word
		// characters on BOTH sides is intraword (e.g. Qwen2.5-7B-Q4_K_M) and is NOT
		// emphasis — fall through so it is escaped to a literal underscore, not consumed
		// as an italic delimiter (which mangled "Q4_K_M" to "Q4KM").
		intraword := i > 0 && isTelegramWordChar(chars[i-1]) && i+1 < n && isTelegramWordChar(chars[i+1])
		if chars[i] == '_' && !intraword && (i == 0 || chars[i-1] != '_') && i+1 < n && chars[i+1] != '_' {
			if end, ok := findClosingNotDoubled(chars, i+1, '_'); ok {
				inner := string(chars[i+1 : end])
				b.WriteByte('_')
				b.WriteString(telegramEscapeText(inner))
				b.WriteByte('_')
				i = end + 1
				continue
			}
		}

		// Markdown link: [text](url) → [text](url)
		if chars[i] == '[' {
			if linkText, url, endPos, ok := parseMarkdownLink(chars, i); ok {
				b.WriteByte('[')
				b.WriteString(telegramEscapeText(linkText))
				b.WriteString("](")
				b.WriteString(url) // URLs don't get escaped
				b.WriteByte(')')
				i = endPos
				continue
			}
		}

		// Regular character — escape if special.
		if strings.ContainsRune(telegramSpecialChars, chars[i]) {
			b.WriteByte('\\')
		}
		b.WriteRune(chars[i])
		i++
	}

	return b.String()
}

// findClosingLiteral finds the next occurrence of delim starting at start
// without treating backslashes as escapes (CommonMark inline code semantics).
func findClosingLiteral(chars []rune, start int, delim rune) (int, bool) {
	for i := start; i < len(chars); i++ {
		if chars[i] == delim {
			return i, true
		}
	}
	return 0, false
}

// findClosing finds the next occurrence of delim starting at start,
// skipping backslash-escaped characters.
func findClosing(chars []rune, start int, delim rune) (int, bool) {
	i := start
	for i < len(chars) {
		if chars[i] == '\\' {
			i += 2
			continue
		}
		if chars[i] == delim {
			return i, true
		}
		i++
	}
	return 0, false
}

// findDoubleClosing finds the next occurrence of two consecutive delim
// characters starting at start.
func findDoubleClosing(chars []rune, start int, delim rune) (int, bool) {
	i := start
	for i+1 < len(chars) {
		if chars[i] == '\\' {
			i += 2
			continue
		}
		if chars[i] == delim && chars[i+1] == delim {
			return i, true
		}
		i++
	}
	return 0, false
}

// findClosingNotDoubled finds the next single occurrence of delim that is
// NOT immediately followed by another delim (to distinguish * from **).
func findClosingNotDoubled(chars []rune, start int, delim rune) (int, bool) {
	i := start
	for i < len(chars) {
		if chars[i] == '\\' {
			i += 2
			continue
		}
		if chars[i] == delim {
			if i+1 < len(chars) && chars[i+1] == delim {
				i += 2 // skip doubled
				continue
			}
			return i, true
		}
		i++
	}
	return 0, false
}

// parseMarkdownLink parses [text](url) starting at chars[start].
// Returns (linkText, url, endPosition, ok).
func parseMarkdownLink(chars []rune, start int) (string, string, int, bool) {
	if start >= len(chars) || chars[start] != '[' {
		return "", "", 0, false
	}
	i := start + 1
	depth := 1
	for i < len(chars) && depth > 0 {
		if chars[i] == '[' {
			depth++
		}
		if chars[i] == ']' {
			depth--
		}
		if depth > 0 {
			i++
		}
	}
	if depth != 0 || i >= len(chars) {
		return "", "", 0, false
	}
	linkText := string(chars[start+1 : i])
	i++ // skip ]
	if i >= len(chars) || chars[i] != '(' {
		return "", "", 0, false
	}
	i++ // skip (
	urlStart := i
	parenDepth := 1
	for i < len(chars) && parenDepth > 0 {
		if chars[i] == '(' {
			parenDepth++
		}
		if chars[i] == ')' {
			parenDepth--
		}
		if parenDepth > 0 {
			i++
		}
	}
	if parenDepth != 0 {
		return "", "", 0, false
	}
	url := string(chars[urlStart:i])
	return linkText, url, i + 1, true
}
