package mail

import "bytes"

// HeaderField is one RFC 5322 header field with its folded continuation lines.
type HeaderField struct {
	// Name is the field name as written, without the colon or any whitespace before it.
	// Empty when the line has no colon.
	Name string
	// Raw is the field exactly as received, including folds and the final line terminator.
	// DKIM "simple" canonicalization and the Authentication-Results audit record both need the
	// original bytes, so nothing here is trimmed or re-folded.
	Raw []byte
}

// SplitHeaders splits a raw message into its header fields (top to bottom) and its body. The
// body is everything after the first empty line, or empty when there is none.
func SplitHeaders(raw []byte) (fields []HeaderField, body []byte) {
	rest := raw
	for len(rest) > 0 {
		end := bytes.IndexByte(rest, '\n') + 1
		if end == 0 {
			end = len(rest)
		}
		line := rest[:end]
		rest = rest[end:]
		if len(bytes.TrimRight(line, "\r\n")) == 0 {
			return fields, rest
		}
		if (line[0] == ' ' || line[0] == '\t') && len(fields) > 0 {
			last := &fields[len(fields)-1]
			last.Raw = append(last.Raw, line...)
			continue
		}
		name := ""
		if colon := bytes.IndexByte(line, ':'); colon >= 0 {
			name = string(bytes.TrimRight(line[:colon], " \t"))
		}
		fields = append(fields, HeaderField{Name: name, Raw: append([]byte(nil), line...)})
	}
	return fields, nil
}
