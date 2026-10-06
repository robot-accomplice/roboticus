package tools

import "bytes"

// binarySignature maps a file's leading magic bytes to a name the agent can act on, plus the remedy
// where one exists. Naming the format matters more than detecting it: "this is a PDF, convert it"
// leads somewhere, while "read failed" invites the agent to retry the same call or guess at the
// contents from the filename.
type binarySignature struct {
	magic  []byte
	name   string
	remedy string
}

var binarySignatures = []binarySignature{
	{[]byte("%PDF-"), "a PDF", "convert it to markdown first (see the pdf-to-markdown skill)"},
	{[]byte("PK\x03\x04"), "a zip-based document (docx/xlsx/pptx/jar/zip)", "extract it before reading, or ask for a text export"},
	{[]byte("\x89PNG\r\n\x1a\n"), "a PNG image", "attach it as an image instead of reading it as text"},
	{[]byte("\xff\xd8\xff"), "a JPEG image", "attach it as an image instead of reading it as text"},
	{[]byte("GIF8"), "a GIF image", "attach it as an image instead of reading it as text"},
	{[]byte("OggS"), "an Ogg media file", "transcribe it rather than reading it as text"},
	{[]byte("ID3"), "an MP3 audio file", "transcribe it rather than reading it as text"},
	{[]byte("\x1f\x8b"), "gzip-compressed data", "decompress it before reading"},
	{[]byte("SQLite format 3\x00"), "a SQLite database", "query it rather than reading it as text"},
	{[]byte("\x7fELF"), "an ELF binary", "it has no readable text content"},
	{[]byte("\xcf\xfa\xed\xfe"), "a Mach-O binary", "it has no readable text content"},
	{[]byte("Bud1"), "a macOS .DS_Store index", "it is filesystem metadata with no readable content"},
}

// DescribeBinaryContent names the format when a file's bytes are not readable text, and reports
// whether the read should be refused.
//
// WHY REFUSE RATHER THAN RETURN THE BYTES: returning binary under a SUCCESS status is the worst of
// both worlds. The caller believes it has the file's contents, so nothing prompts it to try another
// approach, and the bytes occupy context while carrying no meaning. Observed consequence: handed a
// PDF, an agent read it "successfully", got binary, and then spent roughly ten tool calls probing for
// extraction tools and attempting three package installs on the host to compensate. A refusal that
// names the format ends that in one call. A .DS_Store blob has also reached a user's answer this way.
//
// Detection is deliberately conservative, because a false positive silently blocks a legitimate read.
// A NUL byte or a known magic signature is decisive; text in a non-UTF-8 encoding (latin-1 and
// friends) has neither, so it still reads normally rather than being refused for being unfamiliar.
func DescribeBinaryContent(data []byte) (description, remedy string, isBinary bool) {
	if len(data) == 0 {
		return "", "", false
	}
	for _, sig := range binarySignatures {
		if bytes.HasPrefix(data, sig.magic) {
			return sig.name, sig.remedy, true
		}
	}
	// A NUL byte does not occur in text of any encoding this tool is expected to read, so it is a
	// reliable signal for a format that carries no magic number of its own.
	if head := data; len(head) > binaryProbeBytes {
		head = head[:binaryProbeBytes]
		if bytes.IndexByte(head, 0) >= 0 {
			return "binary data", "it has no readable text content", true
		}
	} else if bytes.IndexByte(head, 0) >= 0 {
		return "binary data", "it has no readable text content", true
	}
	return "", "", false
}

// binaryProbeBytes bounds how much of a large file is inspected. A format that is going to announce
// itself does so in its first bytes, and scanning a whole megabyte to reach the same verdict is waste.
const binaryProbeBytes = 8192
