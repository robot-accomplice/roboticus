package channels

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/core"
)

func promptEmailConnect(in io.Reader, out io.Writer, scanner *bufio.Scanner) (map[string]any, map[string]string, []string, error) {
	secrets := map[string]string{}
	preset := strings.ToLower(promptDefault(out, scanner, "Mail provider preset [gmail/proton-bridge/custom]", "gmail"))
	imapHost, imapPort, imapSec := "imap.gmail.com", 993, "tls"
	smtpHost, smtpPort, smtpSec := "smtp.gmail.com", 465, "tls"
	defaultAuthserv := "mx.google.com"
	switch preset {
	case "proton-bridge":
		imapHost, imapPort, imapSec = "127.0.0.1", 1143, "starttls"
		smtpHost, smtpPort, smtpSec = "127.0.0.1", 1025, "starttls"
		defaultAuthserv = ""
	case "custom":
		imapHost = promptLine(out, scanner, "IMAP host: ")
		imapPort, _ = strconv.Atoi(promptDefault(out, scanner, "IMAP port", "993"))
		imapSec = promptDefault(out, scanner, "IMAP security [auto/tls/starttls/plain]", "tls")
		smtpHost = promptLine(out, scanner, "SMTP host: ")
		smtpPort, _ = strconv.Atoi(promptDefault(out, scanner, "SMTP port", "587"))
		smtpSec = promptDefault(out, scanner, "SMTP security [auto/tls/starttls/plain]", "starttls")
		defaultAuthserv = ""
	default:
		_, _ = fmt.Fprintln(out, "Note: Gmail / Google Workspace rejects normal account passwords for IMAP/SMTP. Use an App Password (with 2-Step Verification) or XOAUTH2.")
	}

	user := promptLine(out, scanner, "Mailbox username (email address): ")
	fromAddr := promptDefault(out, scanner, "From address", user)
	senders := parseStringCSV(promptLine(out, scanner, "Allowed sender addresses (comma-separated, e.g. operator@example.com): "))
	authserv := promptDefault(out, scanner, "Receiving mail authserv_id (for DKIM/DMARC operator auth)", defaultAuthserv)
	authMode := strings.ToLower(promptDefault(out, scanner, "Auth mode [password/oauth2]", "password"))

	emailSec := map[string]any{
		"enabled":         true,
		"imap_host":       imapHost,
		"imap_port":       imapPort,
		"imap_security":   imapSec,
		"smtp_host":       smtpHost,
		"smtp_port":       smtpPort,
		"smtp_security":   smtpSec,
		"username":        user,
		"from_address":    fromAddr,
		"allowed_senders": senders,
		"authserv_id":     authserv,
		"use_oauth2":      authMode == "oauth2",
	}
	if authMode == "oauth2" {
		emailSec["oauth2_token_url"] = promptDefault(out, scanner, "OAuth2 token URL", "https://oauth2.googleapis.com/token")
		emailSec["oauth2_client_id"] = promptLine(out, scanner, "OAuth2 client ID: ")
		if refTok, err := promptSecret(in, out, scanner, "OAuth2 refresh token (hidden): "); err != nil {
			return nil, nil, nil, err
		} else if refTok != "" {
			secrets["email_oauth2_refresh_token"] = refTok
		}
		if cliSec, err := promptSecret(in, out, scanner, "OAuth2 client secret (hidden, optional): "); err != nil {
			return nil, nil, nil, err
		} else if cliSec != "" {
			secrets["email_oauth2_client_secret"] = cliSec
		}
	} else {
		if pwd, err := promptSecret(in, out, scanner, "Email password / App Password (hidden): "); err != nil {
			return nil, nil, nil, err
		} else if pwd != "" {
			secrets["email_password"] = pwd
		}
	}

	var operatorIDs []string
	for _, s := range senders {
		operatorIDs = append(operatorIDs, "email:"+strings.ToLower(s))
	}
	patch := map[string]any{
		"channels": map[string]any{"email": emailSec},
	}
	if authserv != "" {
		patch["dkim"] = map[string]any{"enabled": true}
	}
	return patch, secrets, operatorIDs, nil
}

func keystoreKeysForPlatform(platform string, cfg *core.Config) []string {
	switch platform {
	case "telegram":
		keys := []string{"telegram_bot_token"}
		if cfg != nil && cfg.Channels.Telegram != nil && cfg.Channels.Telegram.TokenRef != "" {
			keys = mergeUniqueStrings(keys, []string{cfg.Channels.Telegram.TokenRef})
		}
		return keys
	case "slack":
		return []string{"slack_user_token", "slack_bot_token", "slack_app_token"}
	case "email":
		return []string{"email_password", "email_oauth2_token", "email_oauth2_refresh_token", "email_oauth2_client_secret"}
	case "calendar":
		keys := []string{"calendar_password", "calendar_oauth2_refresh_token", "calendar_oauth2_client_secret"}
		if cfg != nil && cfg.Channels.Calendar != nil && cfg.Channels.Calendar.CredentialRef != "" {
			keys = mergeUniqueStrings(keys, []string{cfg.Channels.Calendar.CredentialRef})
		}
		return keys
	case "discord":
		return []string{"discord_bot_token"}
	case "whatsapp":
		return []string{"whatsapp_api_token"}
	case "matrix":
		return []string{"matrix_access_token"}
	default:
		return nil
	}
}

func promptLine(out io.Writer, scanner *bufio.Scanner, prompt string) string {
	_, _ = fmt.Fprint(out, prompt)
	if scanner.Scan() {
		return strings.TrimSpace(scanner.Text())
	}
	return ""
}

func promptDefault(out io.Writer, scanner *bufio.Scanner, label, def string) string {
	if def != "" {
		_, _ = fmt.Fprintf(out, "%s [%s]: ", label, def)
	} else {
		_, _ = fmt.Fprintf(out, "%s: ", label)
	}
	if scanner.Scan() {
		if v := strings.TrimSpace(scanner.Text()); v != "" {
			return v
		}
	}
	return def
}

func promptSecret(in io.Reader, out io.Writer, scanner *bufio.Scanner, prompt string) (string, error) {
	_, _ = fmt.Fprint(out, prompt)
	val, err := cmdutil.ReadSecretLine(in, scanner)
	if err != nil {
		return "", err
	}
	_, _ = fmt.Fprintln(out)
	return strings.TrimSpace(val), nil
}

func parseStringCSV(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if s := strings.TrimSpace(part); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseInt64CSV(raw string) ([]int64, error) {
	var out []int64
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("invalid integer %q", s)
		}
		out = append(out, v)
	}
	return out, nil
}

func mergeUniqueStrings(base, extra []string) []string {
	seen := make(map[string]bool, len(base)+len(extra))
	out := make([]string, 0, len(base)+len(extra))
	for _, s := range append(append([]string(nil), base...), extra...) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}
