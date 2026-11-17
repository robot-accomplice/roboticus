package channel

import (
	"regexp"
	"strconv"
	"strings"

	"kopos/internal/core"
)

var mdLinkRe = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
var whatsappBoldRe = regexp.MustCompile(`\*\*([^*\n]+)\*\*`)

// Formatter converts LLM Markdown output into platform-native syntax.
type Formatter interface {
	Platform() string
	Format(content string) string
}

// FormatFor returns a formatter for the given platform.
// Unknown platforms fall back to WebFormatter (preserves Markdown).
func FormatFor(platform string) Formatter {
	switch strings.ToLower(platform) {
	case "telegram":
		return &TelegramFormatter{}
	case "discord":
		return &DiscordFormatter{}
	case "whatsapp":
		return &WhatsAppFormatter{}
	case "signal":
		return &SignalFormatter{}
	case "email":
		return &EmailFormatter{}
	case "voice":
		return &VoiceFormatter{}
	case "matrix":
		return &MatrixFormatter{}
	case "slack":
		return &SlackFormatter{}
	default:
		return &WebFormatter{}
	}
}

// --- Pre-processing (all platforms) ---

var (
	internalMetadataRe = regexp.MustCompile(`(?m)^\[(Delegated to|Delegation from|Tool call|Tool result|Internal).*\].*$`)
	orchestrationRe    = regexp.MustCompile(`(?m)^---orchestration.*$`)
	bracketCitationRe  = regexp.MustCompile(`\[\d+\]`)
	multiBlankRe       = regexp.MustCompile(`\n{3,}`)
	voiceRolePrefixRe  = regexp.MustCompile(`(?i)^\s*(assistant|agent|kopos)\s*:\s*(.+)$`)
)

func preprocess(content string) string {
	content = stripControlChars(content)
	content = internalMetadataRe.ReplaceAllString(content, "")
	content = orchestrationRe.ReplaceAllString(content, "")
	content = bracketCitationRe.ReplaceAllString(content, "")
	content = multiBlankRe.ReplaceAllString(content, "\n\n")
	return strings.TrimSpace(content)
}

// --- Discord Formatter ---

// DiscordFormatter passes through Markdown (Discord supports it natively).
type DiscordFormatter struct{}

func (f *DiscordFormatter) Platform() string { return "discord" }
func (f *DiscordFormatter) Format(content string) string {
	return preprocess(content)
}

// --- WhatsApp Formatter ---

// WhatsAppFormatter converts Markdown to WhatsApp Cloud API syntax.
// WhatsApp supports: *bold*, _italic_, ~strikethrough~, ```monospace```.
// Markdown links become bare URLs.
type WhatsAppFormatter struct{}

func (f *WhatsAppFormatter) Platform() string { return "whatsapp" }

func (f *WhatsAppFormatter) Format(content string) string {
	content = preprocess(content)

	var out []string
	inFence := false
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			if inFence {
				out = append(out, "```")
				inFence = false
			} else {
				out = append(out, "```") // strip language hint
				inFence = true
			}
			continue
		}
		if inFence {
			out = append(out, line)
			continue
		}
		// Markdown table → wrap verbatim in a code block. WhatsApp renders text in
		// a proportional font, so an un-wrapped table's columns do not align;
		// ```monospace``` preserves the column layout.
		if end := tableBlockEnd(lines, i); end > i {
			out = append(out, "```")
			for _, t := range lines[i:end] {
				out = append(out, strings.TrimRight(t, " \t"))
			}
			out = append(out, "```")
			i = end - 1
			continue
		}
		out = append(out, whatsappConvertLine(line))
	}
	if inFence {
		out = append(out, "```")
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func whatsappConvertLine(line string) string {
	trimmed := strings.TrimSpace(line)

	// Headers → bold.
	if rest, ok := strings.CutPrefix(trimmed, "### "); ok {
		return "*" + strings.TrimSpace(rest) + "*"
	}
	if rest, ok := strings.CutPrefix(trimmed, "## "); ok {
		return "*" + strings.TrimSpace(rest) + "*"
	}
	if rest, ok := strings.CutPrefix(trimmed, "# "); ok {
		return "*" + strings.TrimSpace(rest) + "*"
	}

	withCodeTokens, restoreCode := protectWhatsAppCodeSpans(trimmed)
	converted := mdLinkRe.ReplaceAllString(withCodeTokens, "$2")
	converted = whatsappBoldRe.ReplaceAllString(converted, "*$1*")
	if restoreCode != nil {
		converted = restoreCode.Replace(converted)
	}
	return converted
}

func protectWhatsAppCodeSpans(text string) (string, *strings.Replacer) {
	if !strings.ContainsRune(text, '`') {
		return text, nil
	}
	var (
		b            strings.Builder
		replacements []string
	)
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] != '`' {
			b.WriteByte(text[i])
			i++
			continue
		}
		relEnd := strings.IndexByte(text[i+1:], '`')
		if relEnd < 0 {
			b.WriteByte(text[i])
			i++
			continue
		}
		code := text[i+1 : i+1+relEnd]
		token := "\x00WA_CODE_" + strconv.Itoa(len(replacements)/2) + "\x00"
		b.WriteString(token)
		replacements = append(replacements, token, "```"+code+"```")
		i += relEnd + 2
	}
	if len(replacements) == 0 {
		return text, nil
	}
	return b.String(), strings.NewReplacer(replacements...)
}

// --- Signal Formatter ---

// SignalFormatter strips all Markdown (Signal has no rich text support).
// Prefixes output with 🤖 to distinguish agent responses in Notes-to-Self
// threads (Rust parity: format_plain_terminal with robot_prefix=true).
type SignalFormatter struct{}

func (f *SignalFormatter) Platform() string { return "signal" }

func (f *SignalFormatter) Format(content string) string {
	body := formatPlainTerminal(content)
	if body == "" {
		return body
	}
	return core.ChannelRobotPrefix + body
}

// formatPlainTerminal converts Markdown to clean plain text for no-markup
// channels. Shared by Signal (with prefix) and Voice (without).
func formatPlainTerminal(content string) string {
	content = preprocess(content)

	var lines []string
	inCode := false
	for _, line := range strings.Split(content, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			inCode = !inCode
			continue // drop fence markers
		}
		if inCode {
			lines = append(lines, "  "+line)
			continue
		}

		// Strip headers.
		plain := strings.TrimLeft(line, "# ")
		if line != plain {
			plain = strings.TrimSpace(plain)
		}

		// Strip inline formatting.
		plain = strings.ReplaceAll(plain, "**", "")
		plain = strings.ReplaceAll(plain, "__", "")
		plain = strings.ReplaceAll(plain, "~~", "")
		plain = strings.ReplaceAll(plain, "`", "")

		// Strip markdown links: [text](url) → url.
		plain = stripMarkdownLinks(plain)

		lines = append(lines, plain)
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

// stripMarkdownLinks replaces [text](url) with just url (for channels
// that only support bare links). Uses character-level parsing for
// correctness with nested brackets.
func stripMarkdownLinks(text string) string {
	chars := []rune(text)
	var b strings.Builder
	b.Grow(len(text))
	i := 0
	for i < len(chars) {
		if chars[i] == '[' {
			if _, url, endPos, ok := parseMarkdownLink(chars, i); ok {
				b.WriteString(url)
				i = endPos
				continue
			}
		}
		b.WriteRune(chars[i])
		i++
	}
	return b.String()
}

// --- Email Formatter ---

// EmailFormatter preserves Markdown for HTML-capable email clients.
type EmailFormatter struct{}

func (f *EmailFormatter) Platform() string { return "email" }
func (f *EmailFormatter) Format(content string) string {
	return preprocess(content)
}

// --- Voice Formatter ---

// VoiceFormatter strips all formatting for TTS output. Produces clean
// spoken-word text: no markdown, no code blocks, no URLs.
type VoiceFormatter struct{}

func (f *VoiceFormatter) Platform() string { return "voice" }
func (f *VoiceFormatter) Format(content string) string {
	content = preprocess(content)
	content = voicePreferredSpokenContent(content)
	content = unescapeMarkdownV2Text(content)

	var b strings.Builder
	inCode := false
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "```") {
			inCode = !inCode
			if !inCode {
				b.WriteString("(end of code)\n")
			} else {
				b.WriteString("(code block)\n")
			}
			continue
		}
		if inCode {
			continue // Skip code block contents for voice.
		}
		if voiceInternalNarrativeLine(line) {
			continue
		}

		// Strip markdown.
		line = strings.ReplaceAll(line, "**", "")
		line = strings.ReplaceAll(line, "__", "")
		line = strings.ReplaceAll(line, "~~", "")
		line = strings.ReplaceAll(line, "`", "")
		for strings.HasPrefix(line, "# ") {
			line = line[2:]
		}

		// Links → just the text, drop URL.
		line = mdLinkRe.ReplaceAllString(line, "$1")

		// Strip bullet markers.
		line = strings.TrimPrefix(line, "- ")
		line = strings.TrimPrefix(line, "* ")

		if trimmed := strings.TrimSpace(line); trimmed != "" {
			b.WriteString(trimmed + " ")
		}
	}
	return strings.TrimSpace(b.String())
}

func unescapeMarkdownV2Text(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	escaped := false
	for _, r := range text {
		if escaped {
			if strings.ContainsRune(telegramSpecialChars, r) {
				b.WriteRune(r)
			} else {
				b.WriteRune('\\')
				b.WriteRune(r)
			}
			escaped = false
			continue
		}
		if r == '\\' {
			escaped = true
			continue
		}
		b.WriteRune(r)
	}
	if escaped {
		b.WriteRune('\\')
	}
	return b.String()
}

func voicePreferredSpokenContent(content string) string {
	lines := strings.Split(content, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		matches := voiceRolePrefixRe.FindStringSubmatch(lines[i])
		if len(matches) == 3 {
			lines[i] = matches[2]
			return strings.Join(lines[i:], "\n")
		}
	}
	return content
}

func voiceInternalNarrativeLine(line string) bool {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" {
		return false
	}
	lower := strings.ToLower(trimmed)
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		return true
	}
	if strings.HasPrefix(trimmed, "###") {
		return true
	}
	if strings.HasPrefix(trimmed, core.CLIBullet) {
		return true
	}
	return strings.Contains(lower, "answer generating mode") ||
		strings.Contains(lower, "directive status") ||
		strings.Contains(lower, "response appropriateness") ||
		strings.Contains(lower, "user intent identified") ||
		strings.Contains(lower, "system detected") ||
		strings.Contains(lower, "current local time")
}

// --- Matrix Formatter ---

// MatrixFormatter converts Markdown to Matrix's HTML-subset format.
// Matrix supports a subset of HTML in formatted_body.
type MatrixFormatter struct{}

func (f *MatrixFormatter) Platform() string { return "matrix" }

// matrixBoldRe matches **text** for bold conversion.
var matrixBoldRe = regexp.MustCompile(`\*\*([^*]+)\*\*`)

// matrixItalicRe matches *text* for italic conversion (after bold is handled).
var matrixItalicRe = regexp.MustCompile(`\*([^*]+)\*`)

// matrixInlineCodeRe matches `code` for inline code conversion.
var matrixInlineCodeRe = regexp.MustCompile("`([^`]+)`")

func (f *MatrixFormatter) Format(content string) string {
	content = preprocess(content)

	var b strings.Builder
	inCode := false
	for _, line := range strings.Split(content, "\n") {
		if strings.HasPrefix(line, "```") {
			if inCode {
				b.WriteString("</code></pre>\n")
			} else {
				lang := strings.TrimPrefix(line, "```")
				if lang != "" {
					b.WriteString("<pre><code class=\"language-" + lang + "\">")
				} else {
					b.WriteString("<pre><code>")
				}
			}
			inCode = !inCode
			continue
		}
		if inCode {
			b.WriteString(line + "\n")
			continue
		}

		// Headers -> HTML.
		if strings.HasPrefix(line, "### ") {
			b.WriteString("<h3>" + strings.TrimPrefix(line, "### ") + "</h3>\n")
			continue
		}
		if strings.HasPrefix(line, "## ") {
			b.WriteString("<h2>" + strings.TrimPrefix(line, "## ") + "</h2>\n")
			continue
		}
		if strings.HasPrefix(line, "# ") {
			b.WriteString("<h1>" + strings.TrimPrefix(line, "# ") + "</h1>\n")
			continue
		}

		// Inline formatting: bold, italic, code, links.
		line = matrixBoldRe.ReplaceAllString(line, "<strong>$1</strong>")
		line = matrixItalicRe.ReplaceAllString(line, "<em>$1</em>")
		line = matrixInlineCodeRe.ReplaceAllString(line, "<code>$1</code>")
		line = mdLinkRe.ReplaceAllString(line, `<a href="$2">$1</a>`)

		b.WriteString(line + "\n")
	}
	return strings.TrimSpace(b.String())
}

// --- Web Formatter ---

// WebFormatter preserves Markdown for client-side rendering.
type WebFormatter struct{}

func (f *WebFormatter) Platform() string { return "web" }
func (f *WebFormatter) Format(content string) string {
	return preprocess(content)
}
