package tools

import (
	"strings"
	"testing"
)

// A binary file must be refused with its format named, never returned as "successful" bytes.
//
// WHY THIS MATTERS: read_file previously returned binary under a SUCCESS status, so the caller had no
// reason to try anything else. Handed a PDF, an agent read it "successfully", received binary, and
// then spent roughly ten tool calls probing for pdftotext/mutool/fitz and attempting three package
// installs on the host to compensate. A .DS_Store blob reached a user's answer the same way. Naming
// the format is the part that ends it in one call: "this is a PDF, convert it" leads somewhere,
// "read failed" invites a retry of the identical call.
func TestDescribeBinaryContent_NamesTheFormatAndRemedy(t *testing.T) {
	cases := map[string]struct {
		data     []byte
		wantName string
	}{
		"pdf":        {[]byte("%PDF-1.7\n%\xc7\xec\x8f\xa2"), "a PDF"},
		"docx/zip":   {[]byte("PK\x03\x04\x14\x00\x06\x00"), "zip-based document"},
		"png":        {[]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"), "a PNG image"},
		"jpeg":       {[]byte("\xff\xd8\xff\xe0\x00\x10JFIF"), "a JPEG image"},
		"sqlite":     {[]byte("SQLite format 3\x00extra"), "a SQLite database"},
		"ds_store":   {[]byte("Bud1\x00\x00\x00\x08"), ".DS_Store"},
		"gzip":       {[]byte("\x1f\x8b\x08\x00"), "gzip"},
		"nul-in-mid": {append([]byte("looks like text at first"), 0x00, 0x01, 0x02), "binary data"},
	}
	for name, c := range cases {
		desc, remedy, isBinary := DescribeBinaryContent(c.data)
		if !isBinary {
			t.Errorf("%s: not detected as binary", name)
			continue
		}
		if !strings.Contains(desc, c.wantName) {
			t.Errorf("%s: description %q does not name the format (want it to contain %q)", name, desc, c.wantName)
		}
		if strings.TrimSpace(remedy) == "" {
			t.Errorf("%s: no remedy offered; naming a problem without a next step invites a blind retry", name)
		}
	}
}

// Detection must be conservative, because a false positive silently blocks a legitimate read. Text in
// a non-UTF-8 encoding is still text: it carries no NUL byte and no magic signature, so it must read
// normally rather than being refused for being unfamiliar.
func TestDescribeBinaryContent_LeavesTextAlone(t *testing.T) {
	cases := map[string][]byte{
		"ascii":                []byte("# Heading\n\nplain prose.\n"),
		"utf-8 with accents":   []byte("Genève, Springfield, naïve café — em dash and all.\n"),
		"latin-1 high bytes":   {0x47, 0x65, 0x6e, 0xe8, 0x76, 0x65, 0x0a}, // "Genève" in latin-1
		"json (text, not bin)": []byte(`{"tabs":[{"index":0}]}`),
		"empty file":           {},
		"leading whitespace":   []byte("\n\n   still text\n"),
	}
	for name, data := range cases {
		if desc, _, isBinary := DescribeBinaryContent(data); isBinary {
			t.Errorf("%s: text was refused as %q; a false positive blocks a legitimate read", name, desc)
		}
	}
}

// A magic signature is only meaningful at the start of the file. A text file that merely mentions
// "%PDF-" in its prose is still a text file.
func TestDescribeBinaryContent_MagicOnlyCountsAtTheStart(t *testing.T) {
	prose := []byte("The header of a PDF begins with the bytes %PDF- followed by a version number.\n")
	if desc, _, isBinary := DescribeBinaryContent(prose); isBinary {
		t.Errorf("prose describing a magic number was refused as %q", desc)
	}
}
