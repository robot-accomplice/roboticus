package mail

import (
	"encoding/base64"
	"fmt"
	"strings"
)

func parseRawMessage(raw string) (from, subject, body string) {
	header, body, ok := strings.Cut(raw, "\n\n")
	if !ok {
		header, body, _ = strings.Cut(raw, "\r\n\r\n")
	}
	from, subject = parseHeaderFields(header)
	return from, subject, truncateBody(strings.TrimSpace(body))
}

func parseHeaderFields(header string) (from, subject string) {
	for _, line := range strings.Split(header, "\n") {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "from:") {
			from = strings.TrimSpace(line[5:])
		}
		if strings.HasPrefix(lower, "subject:") {
			subject = strings.TrimSpace(line[8:])
		}
	}
	return from, subject
}

func BuildXOAuth2Token(username, accessToken string) string {
	sasl := fmt.Sprintf("user=%s\x01auth=Bearer %s\x01\x01", username, accessToken)
	return base64.StdEncoding.EncodeToString([]byte(sasl))
}
