package mail

import (
	"fmt"
	"strconv"
	"strings"
)

// imapMIMEHeaderFields are the header fields the MIME walk reads.
//
// A FETCH that omits them returns a header block with no Content-Type. The walk
// then reads the message as text/plain and returns one part holding the whole
// MIME source, which is the flat body the walk exists to replace. The inbox-read
// fetch asks for these fields. The poll fetch takes the whole message, so it has them.
const imapMIMEHeaderFields = "CONTENT-TYPE CONTENT-TRANSFER-ENCODING"

// fetchedMessage is one message read by the poll FETCH.
type fetchedMessage struct {
	From, Subject, Body string
	Attachments         []Attachment
	Parts               []Part
	Thread              threadHeaders
	// Raw is the whole message with CRLF line ends, for sender authentication.
	// Nil when it exceeded MaxRawMessageBytes.
	Raw []byte
}

// imapFetch fetches the whole message so sender authentication can verify the exact signed
// bytes. The old HEADER.FIELDS (FROM SUBJECT) + TEXT fetch discarded Authentication-Results
// and every header a DKIM signature covers.
//
// It uses BODY.PEEK[], so the fetch itself sets no flag. imapSession sets \Seen with its own
// STORE when MarkSeen is on, for a delivered message and for one the allowlist or subject
// filter skipped. A skipped message therefore stays out of the next UNSEEN search, and a
// MarkSeen=false poll leaves the mailbox as it found it.
func imapFetch(c *imapConn, uid int) (fetchedMessage, error) {
	c.tag++
	tag := fmt.Sprintf("A%03d", c.tag)
	if _, err := c.writer.WriteString(fmt.Sprintf("%s UID FETCH %d (BODY.PEEK[])\r\n", tag, uid)); err != nil {
		return fetchedMessage{}, fmt.Errorf("imap: write failed: %w", err)
	}
	if err := c.writer.Flush(); err != nil {
		return fetchedMessage{}, fmt.Errorf("imap: flush failed: %w", err)
	}
	raw, err := readFetchRaw(c, tag)
	if err != nil {
		return fetchedMessage{}, err
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	m := fetchedMessage{Raw: raw}
	m.From, m.Subject, m.Body, m.Attachments, m.Parts = readRawMessage(text)
	header, _, _ := strings.Cut(text, "\n\n")
	m.Thread = threadHeadersOf(header)
	return m, nil
}

// readFetchRaw consumes a FETCH BODY[] response and returns the exact wire octets
// announced by the {n} literal marker (KOP-410). Reading by octet count via io.ReadFull
// never drifts on bare LF line endings and never mistakes literal content (such as a lone
// ")" or a line starting with the fetch tag) for protocol responses.
// A message over MaxRawMessageBytes is drained (the connection must stay in sync) and
// returned as nil: a truncated message cannot verify, so it fails closed as unauthenticated.
func readFetchRaw(c *imapConn, tag string) ([]byte, error) {
	var buf []byte
	overflow := false
	for {
		text, err := c.readLine()
		if err != nil {
			return nil, fmt.Errorf("imap: connection closed during fetch: %w", err)
		}
		if strings.HasPrefix(text, tag+" OK") {
			if overflow {
				return nil, nil
			}
			return buf, nil
		}
		if strings.HasPrefix(text, tag+" NO") || strings.HasPrefix(text, tag+" BAD") {
			return nil, fmt.Errorf("imap fetch: %s", text)
		}
		if n, ok := literalSize(text); ok {
			lit, tooBig, lerr := c.readLiteral(n)
			if lerr != nil {
				return nil, lerr
			}
			if tooBig {
				overflow, buf = true, nil
			} else if !overflow {
				if len(buf)+len(lit) > MaxRawMessageBytes {
					overflow, buf = true, nil
				} else {
					buf = append(buf, lit...)
				}
			}
		}
	}
}

// literalSize reads the {n} octet count that ends a FETCH line announcing a literal.
func literalSize(line string) (int, bool) {
	if !strings.HasSuffix(line, "}") {
		return 0, false
	}
	open := strings.LastIndexByte(line, '{')
	if open < 0 {
		return 0, false
	}
	n, err := strconv.Atoi(line[open+1 : len(line)-1])
	return n, err == nil && n >= 0
}

// readFetchResponse consumes a FETCH response after its command has been
// written, returning the concatenated HEADER.FIELDS block and BODY[TEXT] block.
// Used by the read-only inbox-read fetch (imapFetchPeek). The inbound poll fetch
// (imapFetch) needs the whole message and uses readFetchRaw.
func readFetchResponse(c *imapConn, tag string) (header, body string, err error) {
	var inHeader, inBody bool
	var headerBuf, bodyBuf strings.Builder
	for {
		text, rerr := c.readLine()
		if rerr != nil {
			break
		}
		if strings.HasPrefix(text, tag+" OK") {
			break
		}
		if strings.HasPrefix(text, tag+" NO") || strings.HasPrefix(text, tag+" BAD") {
			return "", "", fmt.Errorf("imap fetch: %s", text)
		}
		if strings.Contains(text, "HEADER.FIELDS") {
			inHeader, inBody = true, false
			continue
		}
		if strings.Contains(text, "BODY[TEXT]") {
			inHeader, inBody = false, true
			continue
		}
		if text == ")" {
			inHeader, inBody = false, false
			continue
		}
		// Cap accumulation: a huge (or malicious) message must not grow these
		// buffers without bound before truncateBody runs. Once a buffer reaches
		// the cap we stop appending but keep scanning, so the FETCH response is
		// fully drained and the connection stays in sync for the next command.
		if inHeader && headerBuf.Len() < MaxBodyBytes {
			headerBuf.WriteString(text + "\n")
		}
		if inBody && bodyBuf.Len() < MaxBodyBytes {
			bodyBuf.WriteString(text + "\n")
		}
	}
	return headerBuf.String(), bodyBuf.String(), nil
}
