package cmdutil

import (
	"bufio"
	"io"
	"os"

	"github.com/charmbracelet/x/term"
)

// ReadSecretLine reads one line of a secret from in. When in is a terminal, the typed characters do
// not show. Otherwise it reads one line with scanner, or with a new scanner over in when scanner is
// nil. A caller that already reads other answers from in passes its own scanner, so the lines after
// the secret stay in order. Empty input gives an empty string and no error.
func ReadSecretLine(in io.Reader, scanner *bufio.Scanner) (string, error) {
	if f, ok := in.(*os.File); ok && term.IsTerminal(f.Fd()) {
		b, err := term.ReadPassword(f.Fd())
		return string(b), err
	}
	if scanner == nil {
		scanner = bufio.NewScanner(in)
	}
	if scanner.Scan() {
		return scanner.Text(), nil
	}
	return "", scanner.Err()
}
