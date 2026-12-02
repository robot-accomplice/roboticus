package turntext

import (
	"fmt"
	"strings"
)

func QuoteOrUnknown(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "(unknown)"
	}
	return fmt.Sprintf("%q", s)
}
