package mail

import (
	"html"
	"regexp"
	"strings"
)

// Attachment describes one non-text part of a message.
//
// The content is NOT carried. The engine reports what arrived so the operator
// and the model can see that a file came with the message. Neither of them acts
// on the bytes, and carrying them would put an arbitrary remote payload into
// every message record for no reader.
type Attachment struct {
	Filename  string
	MediaType string
	Bytes     int
}

// readableBody picks the body a reader wants out of the parts of a message, and
// lists the parts that are files.
//
// The order is text/plain, then text/html with the tags removed, then the
// fallback. The fallback is the caller's own reading of the body, which is what
// the engine showed before the walk existed: a message the walk cannot read
// still reaches the operator as it arrived.
func readableBody(parts []Part, fallback string) (string, []Attachment) {
	var plain, markup string
	var attachments []Attachment

	for _, p := range parts {
		if isAttachment(p) {
			attachments = append(attachments, Attachment{
				Filename:  p.Filename,
				MediaType: p.MediaType,
				Bytes:     len(p.Content),
			})
			continue
		}
		switch strings.ToLower(p.MediaType) {
		case "text/plain":
			if plain == "" {
				plain = p.Content
			}
		case "text/html":
			if markup == "" {
				markup = p.Content
			}
		}
	}

	switch {
	case strings.TrimSpace(plain) != "":
		return strings.TrimSpace(plain), attachments
	case strings.TrimSpace(markup) != "":
		return stripMarkup(markup), attachments
	default:
		return fallback, attachments
	}
}

// readableFetchBody reads the body and the files of a message whose header
// block and body block arrived apart, and bounds the result.
//
// The IMAP paths fetch the two in separate response items. The fallback is the
// flat body, as it is for a whole raw message: a message the walk cannot read
// still reaches the operator as it arrived.
//
// It also returns the parts, for a caller that reads more out of them than the body.
func readableFetchBody(header, rawBody string) (string, []Attachment, []Part) {
	parts := partsFrom(header, rawBody)
	body, attachments := readableBody(parts, strings.TrimSpace(rawBody))
	return truncateBody(body), attachments, parts
}

// isAttachment reports whether a part is a file rather than a body.
//
// A named part is a file, whatever its media type: a sender who attaches
// notes.txt means it as a file. An unnamed part that is not text is also a
// file, because no reader of the message text can use it.
func isAttachment(p Part) bool {
	return p.Filename != "" || !strings.HasPrefix(strings.ToLower(p.MediaType), "text/")
}

// attachmentMetadata renders the attachment list for InboundMessage.Metadata.
//
// One function builds the shape, so every protocol records the same keys. A
// reader that learns the shape from one message can read them all.
func attachmentMetadata(attachments []Attachment) []map[string]any {
	if len(attachments) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(attachments))
	for _, a := range attachments {
		out = append(out, map[string]any{
			"filename":   a.Filename,
			"media_type": a.MediaType,
			"bytes":      a.Bytes,
		})
	}
	return out
}

// The expressions below read markup, not a document tree. A mail body is read,
// not rendered, so the engine needs the words and the line breaks and nothing
// else. Go's regexp engine runs in linear time, and the walk caps the input at
// MaxMIMEContentBytes, so a hostile body cannot make this step expensive.
var (
	markupScript = regexp.MustCompile(`(?is)<script\b.*?</script\s*>`)
	markupStyle  = regexp.MustCompile(`(?is)<style\b.*?</style\s*>`)
	markupBreak  = regexp.MustCompile(`(?i)<\s*(br\s*/?|/p|/div|/tr|/li|/h[1-6])\s*>`)
	markupTag    = regexp.MustCompile(`(?s)<[^>]*>`)
	markupBlanks = regexp.MustCompile(`\n{3,}`)
)

// stripMarkup turns an HTML body into the text a reader sees.
//
// Script and style blocks go first. Their content is not markup and not text:
// left in place, the tag strip would hand the reader a page of CSS.
func stripMarkup(body string) string {
	text := markupScript.ReplaceAllString(body, "")
	text = markupStyle.ReplaceAllString(text, "")
	text = markupBreak.ReplaceAllString(text, "\n")
	text = markupTag.ReplaceAllString(text, "")
	text = html.UnescapeString(text)

	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = strings.TrimSpace(line)
	}
	text = markupBlanks.ReplaceAllString(strings.Join(lines, "\n"), "\n\n")
	return strings.TrimSpace(text)
}
