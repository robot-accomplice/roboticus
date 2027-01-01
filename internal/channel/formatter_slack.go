package channel

import (
	"regexp"
	"strings"

	"roboticus/internal/slackapi"
)

var slackStrikeRe = regexp.MustCompile(`~~([^~\n]+)~~`)

// SlackFormatter converts Markdown to Slack mrkdwn: *bold*, _italic_, ~strike~, `code` and
// ```blocks```. Headers become bold, links become bare URLs (Slack links them itself), and
// tables go in a code block so the columns align.
type SlackFormatter struct{}

func (f *SlackFormatter) Platform() string { return "slack" }

func (f *SlackFormatter) Format(content string) string {
	content = preprocess(content)

	var out []string
	inFence := false
	lines := strings.Split(content, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			out = append(out, "```") // strip any language hint
			inFence = !inFence
			continue
		}
		if inFence {
			out = append(out, line)
			continue
		}
		if end := tableBlockEnd(lines, i); end > i {
			out = append(out, "```")
			for _, t := range lines[i:end] {
				out = append(out, strings.TrimRight(t, " \t"))
			}
			out = append(out, "```")
			i = end - 1
			continue
		}
		out = append(out, slackConvertLine(line))
	}
	if inFence {
		out = append(out, "```")
	}
	// Escape last: the conversions above add no &, < or >, so every one in the output came
	// from the content and must stay literal.
	return slackapi.Escape(strings.TrimSpace(strings.Join(out, "\n")))
}

func slackConvertLine(line string) string {
	trimmed := strings.TrimSpace(line)
	for _, prefix := range []string{"### ", "## ", "# "} {
		if rest, ok := strings.CutPrefix(trimmed, prefix); ok {
			return "*" + strings.TrimSpace(rest) + "*"
		}
	}
	converted := mdLinkRe.ReplaceAllString(line, "$2")
	converted = whatsappBoldRe.ReplaceAllString(converted, "*$1*")
	return slackStrikeRe.ReplaceAllString(converted, "~$1~")
}
