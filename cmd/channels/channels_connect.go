package channels

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"kopos/cmd/internal/cmdutil"
	"kopos/internal/core"
)

// ConnectChannel runs the interactive channel connection flow for platform,
// storing secrets in the local keystore with no echo, writing and validating
// kopos.toml, and printing restart and allowlist guidance (KOP-385).
func ConnectChannel(ctx context.Context, platform string, in io.Reader, out io.Writer) error {
	p := strings.ToLower(strings.TrimSpace(platform))
	if _, ok := channelGuides[p]; !ok {
		return fmt.Errorf("unsupported channel platform %q (supported: %s)", p, strings.Join(supportedGuidePlatforms(), ", "))
	}

	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}
	ks, err := core.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		return fmt.Errorf("open keystore: %w", err)
	}

	scanner := bufio.NewScanner(in)
	patch, secrets, operatorIDs, err := promptChannelConnect(p, in, out, scanner)
	if err != nil {
		return err
	}

	for key, val := range secrets {
		if strings.TrimSpace(val) == "" {
			continue
		}
		if err := ks.Set(key, val); err != nil {
			return fmt.Errorf("set keystore key %q: %w", key, err)
		}
	}
	if len(secrets) > 0 {
		if err := ks.Save(); err != nil {
			return fmt.Errorf("save keystore: %w", err)
		}
	}

	if len(operatorIDs) > 0 {
		merged := mergeUniqueStrings(cfg.Security.OperatorSenderIDs, operatorIDs)
		patch["security"] = map[string]any{
			"operator_sender_ids": merged,
		}
	}

	configPath := core.ConfigFilePath()
	writtenPath, err := core.ApplyConfigPatchAtPathWithOptions(ctx, nil, configPath, patch, core.ConfigPatchOptions{
		AllowAuthoritySurface:  true,
		AllowAuthorityMutation: true,
	})
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	_, _ = fmt.Fprintf(out, "\nConnected %s in %s.\n", p, writtenPath)
	_, _ = fmt.Fprintf(out, "Restart the daemon to apply channel changes (e.g. `kopos serve` or restart your service).\n")
	if len(operatorIDs) == 0 && p != "calendar" {
		_, _ = fmt.Fprintf(out, "Tip: to find an allowlist or operator sender ID, send a message after restart and check the WARN line in the serve log, or run `kopos operator claim`.\n")
	}
	return nil
}

// DisconnectChannel removes the channel config section and its keystore entries
// after confirmation (KOP-385).
func DisconnectChannel(platform string, assumeYes bool, in io.Reader, out io.Writer) error {
	p := strings.ToLower(strings.TrimSpace(platform))
	if _, ok := channelGuides[p]; !ok {
		return fmt.Errorf("unsupported channel platform %q (supported: %s)", p, strings.Join(supportedGuidePlatforms(), ", "))
	}

	if !assumeYes {
		scanner := bufio.NewScanner(in)
		ans := promptLine(out, scanner, fmt.Sprintf("Disconnect %s and remove its config section and keystore secrets? [y/N]: ", p))
		if !strings.EqualFold(ans, "y") && !strings.EqualFold(ans, "yes") {
			_, _ = fmt.Fprintln(out, "Cancelled.")
			return nil
		}
	}

	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return fmt.Errorf("load config: %w", err)
	}

	configPath := core.ConfigFilePath()
	raw, err := os.ReadFile(configPath)
	if err != nil {
		return fmt.Errorf("read config %s: %w", configPath, err)
	}
	var tree map[string]any
	if err := toml.Unmarshal(raw, &tree); err != nil {
		return fmt.Errorf("parse config %s: %w", configPath, err)
	}
	if p == "matrix" {
		delete(tree, "matrix")
	} else if ch, ok := tree["channels"].(map[string]any); ok {
		delete(ch, p)
	}
	updated, err := toml.Marshal(tree)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}
	if _, err := core.WriteConfigRawToPathWithOptions(configPath, updated, core.ConfigPatchOptions{
		AllowAuthoritySurface:  true,
		AllowAuthorityMutation: true,
	}); err != nil {
		return fmt.Errorf("write config: %w", err)
	}

	ks, err := core.OpenKeystoreMachineForConfig(&cfg)
	if err != nil {
		return fmt.Errorf("open keystore: %w", err)
	}
	removed := 0
	for _, key := range keystoreKeysForPlatform(p, &cfg) {
		if _, err := ks.Get(key); err == nil {
			if err := ks.Delete(key); err != nil {
				return fmt.Errorf("delete keystore key %q: %w", key, err)
			}
			removed++
		}
	}
	if removed > 0 {
		if err := ks.Save(); err != nil {
			return fmt.Errorf("save keystore: %w", err)
		}
	}

	_, _ = fmt.Fprintf(out, "Disconnected %s (%d keystore secret(s) removed) in %s.\n", p, removed, configPath)
	_, _ = fmt.Fprintf(out, "Restart the daemon to apply channel changes.\n")
	return nil
}

func promptChannelConnect(platform string, in io.Reader, out io.Writer, scanner *bufio.Scanner) (map[string]any, map[string]string, []string, error) {
	secrets := map[string]string{}
	var operatorIDs []string

	switch platform {
	case "telegram":
		tok, err := promptSecret(in, out, scanner, "Telegram bot token (from @BotFather, hidden): ")
		if err != nil {
			return nil, nil, nil, err
		}
		if tok != "" {
			secrets["telegram_bot_token"] = tok
		}
		rawIDs := promptLine(out, scanner, "Allowed chat IDs (comma-separated numbers, leave blank to configure later): ")
		chatIDs, err := parseInt64CSV(rawIDs)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("allowed_chat_ids: %w", err)
		}
		for _, id := range chatIDs {
			operatorIDs = append(operatorIDs, fmt.Sprintf("telegram:%d", id))
		}
		return map[string]any{
			"channels": map[string]any{
				"telegram": map[string]any{
					"enabled":          true,
					"token_ref":        "telegram_bot_token",
					"allowed_chat_ids": chatIDs,
				},
			},
		}, secrets, operatorIDs, nil

	case "slack":
		mode := strings.ToLower(promptDefault(out, scanner, "Slack mode [user/bot] (user supports search)", "user"))
		if mode != core.SlackModeUser && mode != core.SlackModeBot {
			return nil, nil, nil, fmt.Errorf("slack mode must be %q or %q, got %q", core.SlackModeUser, core.SlackModeBot, mode)
		}
		tokenKey := "slack_user_token"
		tokenLabel := "Slack user token (xoxp-..., hidden): "
		if mode == core.SlackModeBot {
			tokenKey = "slack_bot_token"
			tokenLabel = "Slack bot token (xoxb-..., hidden): "
		}
		tok, err := promptSecret(in, out, scanner, tokenLabel)
		if err != nil {
			return nil, nil, nil, err
		}
		if tok != "" {
			secrets[tokenKey] = tok
		}
		appTok, err := promptSecret(in, out, scanner, "Slack app-level Socket Mode token (xapp-..., hidden): ")
		if err != nil {
			return nil, nil, nil, err
		}
		if appTok != "" {
			secrets["slack_app_token"] = appTok
		}
		users := parseStringCSV(promptLine(out, scanner, "Allowed Slack user IDs (comma-separated U..., e.g. U01234567): "))
		channels := parseStringCSV(promptLine(out, scanner, "Allowed Slack channel IDs (comma-separated C.../D..., optional): "))
		for _, u := range users {
			operatorIDs = append(operatorIDs, "slack:"+u)
		}
		return map[string]any{
			"channels": map[string]any{
				"slack": map[string]any{
					"enabled":             true,
					"mode":                mode,
					"allowed_user_ids":    users,
					"allowed_channel_ids": channels,
				},
			},
		}, secrets, operatorIDs, nil

	case "email":
		return promptEmailConnect(in, out, scanner)

	case "calendar":
		calURL := promptLine(out, scanner, "CalDAV URL (e.g. https://apidata.googleusercontent.com/caldav/v2/<email>/events): ")
		user := promptLine(out, scanner, "Calendar account username: ")
		tz := promptDefault(out, scanner, "Time zone (IANA, e.g. Asia/Dubai)", "UTC")
		hours := promptDefault(out, scanner, "Working hours", "Mon-Fri 09:00-17:00")
		slotsStr := promptDefault(out, scanner, "Proposed slot count", "3")
		slots, err := strconv.Atoi(slotsStr)
		if err != nil || slots < 0 {
			return nil, nil, nil, fmt.Errorf("proposed_slot_count must be a non-negative integer, got %q", slotsStr)
		}
		authMode := strings.ToLower(promptDefault(out, scanner, "Auth mode [password/oauth2]", "password"))
		calSec := map[string]any{
			"enabled":             true,
			"caldav_url":          calURL,
			"username":            user,
			"credential_ref":      "calendar_password",
			"time_zone":           tz,
			"working_hours":       hours,
			"proposed_slot_count": slots,
			"use_oauth2":          authMode == "oauth2",
		}
		if authMode == "oauth2" {
			calSec["oauth2_token_url"] = promptDefault(out, scanner, "OAuth2 token URL", "https://oauth2.googleapis.com/token")
			calSec["oauth2_client_id"] = promptLine(out, scanner, "OAuth2 client ID: ")
			if refTok, err := promptSecret(in, out, scanner, "OAuth2 refresh token (hidden): "); err != nil {
				return nil, nil, nil, err
			} else if refTok != "" {
				secrets["calendar_oauth2_refresh_token"] = refTok
			}
			if cliSec, err := promptSecret(in, out, scanner, "OAuth2 client secret (hidden, optional): "); err != nil {
				return nil, nil, nil, err
			} else if cliSec != "" {
				secrets["calendar_oauth2_client_secret"] = cliSec
			}
		} else {
			if pwd, err := promptSecret(in, out, scanner, "Calendar password / App Password (hidden): "); err != nil {
				return nil, nil, nil, err
			} else if pwd != "" {
				secrets["calendar_password"] = pwd
			}
		}
		return map[string]any{"channels": map[string]any{"calendar": calSec}}, secrets, nil, nil

	case "discord":
		tok, err := promptSecret(in, out, scanner, "Discord bot token (hidden): ")
		if err != nil {
			return nil, nil, nil, err
		}
		if tok != "" {
			secrets["discord_bot_token"] = tok
		}
		appID := promptLine(out, scanner, "Discord application ID: ")
		guilds := parseStringCSV(promptLine(out, scanner, "Allowed guild IDs (comma-separated, optional): "))
		return map[string]any{
			"channels": map[string]any{
				"discord": map[string]any{
					"enabled":           true,
					"token_ref":         "discord_bot_token",
					"application_id":    appID,
					"allowed_guild_ids": guilds,
				},
			},
		}, secrets, nil, nil

	case "whatsapp":
		tok, err := promptSecret(in, out, scanner, "WhatsApp Cloud API token (hidden): ")
		if err != nil {
			return nil, nil, nil, err
		}
		if tok != "" {
			secrets["whatsapp_api_token"] = tok
		}
		phoneID := promptLine(out, scanner, "WhatsApp phone number ID: ")
		verifyTok := promptLine(out, scanner, "Webhook verify token: ")
		nums := parseStringCSV(promptLine(out, scanner, "Allowed phone numbers (comma-separated E.164, optional): "))
		for _, n := range nums {
			operatorIDs = append(operatorIDs, "whatsapp:"+n)
		}
		return map[string]any{
			"channels": map[string]any{
				"whatsapp": map[string]any{
					"enabled":         true,
					"token_ref":       "whatsapp_api_token",
					"phone_number_id": phoneID,
					"verify_token":    verifyTok,
					"allowed_numbers": nums,
				},
			},
		}, secrets, operatorIDs, nil

	case "signal":
		phone := promptLine(out, scanner, "Signal phone number (E.164, e.g. +1234567890): ")
		daemonURL := promptDefault(out, scanner, "signal-cli daemon URL", "http://127.0.0.1:8080")
		nums := parseStringCSV(promptLine(out, scanner, "Allowed phone numbers (comma-separated E.164, optional): "))
		for _, n := range nums {
			operatorIDs = append(operatorIDs, "signal:"+n)
		}
		return map[string]any{
			"channels": map[string]any{
				"signal": map[string]any{
					"enabled":         true,
					"phone_number":    phone,
					"daemon_url":      daemonURL,
					"allowed_numbers": nums,
				},
			},
		}, secrets, operatorIDs, nil

	case "matrix":
		hs := promptLine(out, scanner, "Matrix homeserver URL (e.g. https://matrix.example.com): ")
		tok, err := promptSecret(in, out, scanner, "Matrix access token (hidden): ")
		if err != nil {
			return nil, nil, nil, err
		}
		if tok != "" {
			secrets["matrix_access_token"] = tok
		}
		rooms := parseStringCSV(promptLine(out, scanner, "Allowed room IDs (comma-separated, optional): "))
		return map[string]any{
			"matrix": map[string]any{
				"enabled":        true,
				"homeserver_url": hs,
				"allowed_rooms":  rooms,
			},
		}, secrets, nil, nil
	}
	return nil, nil, nil, fmt.Errorf("unsupported platform %q", platform)
}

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
