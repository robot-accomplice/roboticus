package mail

import (
	"bufio"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	"net/textproto"
	"strings"

	"encoding/base64"
)

const (
	// MaxMIMEContentBytes caps the total decoded content one message yields.
	//
	// A remote party writes the message. Without a cap, one message holds an
	// arbitrary amount of decoded content in memory. MaxBodyBytes caps the flat
	// body for the same reason, and this is the same number.
	MaxMIMEContentBytes = 1 << 20

	// MaxMIMEDepth caps multipart nesting.
	//
	// Each level is a new reader over the level above it. A message that nests
	// without limit walks without limit. Real mail nests two or three levels:
	// multipart/mixed holding a multipart/alternative holding the two bodies.
	MaxMIMEDepth = 10

	defaultMediaType = "text/plain"
)

// Part is one leaf of the MIME tree. A container part is not reported: the
// caller wants the bodies, and a container holds no content of its own.
type Part struct {
	MediaType string
	Params    map[string]string
	// Filename is set when the part names a file, through either the
	// Content-Disposition filename parameter or the Content-Type name parameter.
	Filename string
	Content  string
}

// Parts reads the message headers and returns the leaf parts of the body.
//
// A message that is not multipart yields one part. The walk never fails on
// malformed input: it returns the parts it read. A caller that got no parts
// falls back to its own reading of the body, and a caller that got some parts
// has parts that are real. An error return would force every caller to choose
// between the two, and the choice is the same every time.
func Parts(raw string) ([]Part, error) {
	header, body, ok := strings.Cut(raw, "\n\n")
	if !ok {
		header, body, _ = strings.Cut(raw, "\r\n\r\n")
	}
	return partsFrom(header, body), nil
}

// partsFrom walks a message whose header block and body block are already
// apart.
//
// IMAP fetches the two in separate response items, so there is no raw message
// to cut. Joining them to call Parts would not work: the body of a multipart
// message holds blank lines of its own, so the cut inside Parts would land
// somewhere in the body and read the first part header as the message header.
func partsFrom(header, body string) []Part {
	w := &partWalk{remaining: MaxMIMEContentBytes}
	w.walk(parseMIMEHeader(header), body, 0)
	return w.parts
}

// FindPart returns the first part of a media type.
//
// The match is on the media type alone. A calendar invitation arrives as
// "text/calendar; method=REQUEST; charset=utf-8", and a caller that looks for
// "text/calendar" must find it.
func FindPart(parts []Part, mediaType string) (Part, bool) {
	want := strings.ToLower(strings.TrimSpace(mediaType))
	for _, p := range parts {
		if strings.ToLower(p.MediaType) == want {
			return p, true
		}
	}
	return Part{}, false
}

type partWalk struct {
	parts     []Part
	remaining int
}

func (w *partWalk) walk(header textproto.MIMEHeader, body string, depth int) {
	mediaType, params := contentType(header)

	boundary := params["boundary"]
	if strings.HasPrefix(mediaType, "multipart/") && boundary != "" {
		if depth >= MaxMIMEDepth {
			return
		}
		w.walkMultipart(body, boundary, depth)
		return
	}
	w.appendLeaf(header, mediaType, params, body)
}

func (w *partWalk) walkMultipart(body, boundary string, depth int) {
	// NextRawPart, not NextPart: NextPart decodes base64 itself and removes the
	// header that says so, which would hide the encoding from the leaf and leave
	// quoted-printable undecoded. One decode step, in one place, is the point.
	mr := multipart.NewReader(strings.NewReader(body), boundary)
	for {
		p, err := mr.NextRawPart()
		if err != nil {
			return
		}
		raw, err := io.ReadAll(io.LimitReader(p, int64(w.remaining)+1))
		_ = p.Close()
		if err != nil {
			return
		}
		w.walk(textproto.MIMEHeader(p.Header), string(raw), depth+1)
	}
}

func (w *partWalk) appendLeaf(header textproto.MIMEHeader, mediaType string, params map[string]string, body string) {
	content, ok := w.decode(header.Get("Content-Transfer-Encoding"), body)
	if !ok {
		return
	}
	w.remaining -= len(content)
	w.parts = append(w.parts, Part{
		MediaType: mediaType,
		Params:    params,
		Filename:  filename(header, params),
		Content:   content,
	})
}

// decode applies the content transfer encoding, and reports whether the part
// fits in the remaining budget.
//
// A part that does not fit is dropped whole. Truncating it would hand the caller
// a body that reads as complete and is not, and a half decoded attachment is
// worse than an absent one.
func (w *partWalk) decode(encoding, body string) (string, bool) {
	var r io.Reader = strings.NewReader(body)
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "base64":
		r = base64.NewDecoder(base64.StdEncoding, r)
	case "quoted-printable":
		r = quotedprintable.NewReader(r)
	}

	// An unknown encoding falls through with the content as it is. The walk does
	// not fail: the engine still shows the operator what arrived.
	decoded, err := io.ReadAll(io.LimitReader(r, int64(w.remaining)+1))
	if err != nil && len(decoded) == 0 {
		return "", false
	}
	if len(decoded) > w.remaining {
		return "", false
	}
	return string(decoded), true
}

func contentType(header textproto.MIMEHeader) (string, map[string]string) {
	value := header.Get("Content-Type")
	if strings.TrimSpace(value) == "" {
		return defaultMediaType, map[string]string{}
	}
	// ParseMediaType lowers the media type itself, so this function does not.
	mediaType, params, err := mime.ParseMediaType(value)
	if err != nil {
		return defaultMediaType, map[string]string{}
	}
	return mediaType, params
}

func filename(header textproto.MIMEHeader, typeParams map[string]string) string {
	if value := header.Get("Content-Disposition"); strings.TrimSpace(value) != "" {
		if _, params, err := mime.ParseMediaType(value); err == nil {
			if name := params["filename"]; name != "" {
				return name
			}
		}
	}
	return typeParams["name"]
}

// parseMIMEHeader reads the header block, and keeps the first value of each
// field. See parseHeaderFields: a message that carries a field twice lets the
// sender choose which value a reader believes.
func parseMIMEHeader(header string) textproto.MIMEHeader {
	if strings.TrimSpace(header) == "" {
		return textproto.MIMEHeader{}
	}
	normalized := strings.ReplaceAll(header, "\r\n", "\n")
	r := textproto.NewReader(bufio.NewReader(strings.NewReader(normalized + "\n\n")))
	parsed, err := r.ReadMIMEHeader()
	if err != nil && len(parsed) == 0 {
		return textproto.MIMEHeader{}
	}
	return parsed
}
