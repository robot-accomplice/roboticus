package updatecmd

import (
	"context"
	"fmt"
	"io"
	"strings"

	"roboticus/cmd/internal/cmdutil"
	"roboticus/internal/calendarruntime"
	"roboticus/internal/keystore"
	"roboticus/internal/mailruntime"
	"roboticus/internal/oauth"
)

type serviceOAuthPreset struct {
	name            string
	authURL         string
	tokenURL        string
	scopes          []string
	extraAuthParams map[string]string
	needsSecret     bool
	storesEmail     bool
	storesCalendar  bool
}

var serviceOAuthPresets = map[string]serviceOAuthPreset{
	"google-mail": {
		name:     "google-mail",
		authURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		tokenURL: "https://oauth2.googleapis.com/token",
		scopes:   []string{"https://mail.google.com/"},
		extraAuthParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
		needsSecret: true,
		storesEmail: true,
	},
	"google-calendar": {
		name:     "google-calendar",
		authURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		tokenURL: "https://oauth2.googleapis.com/token",
		scopes:   []string{"https://www.googleapis.com/auth/calendar"},
		extraAuthParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
		needsSecret:    true,
		storesCalendar: true,
	},
	"google": {
		name:     "google",
		authURL:  "https://accounts.google.com/o/oauth2/v2/auth",
		tokenURL: "https://oauth2.googleapis.com/token",
		scopes: []string{
			"https://mail.google.com/",
			"https://www.googleapis.com/auth/calendar",
		},
		extraAuthParams: map[string]string{
			"access_type": "offline",
			"prompt":      "consent",
		},
		needsSecret:    true,
		storesEmail:    true,
		storesCalendar: true,
	},
	"microsoft-mail": {
		name:     "microsoft-mail",
		authURL:  "https://login.microsoftonline.com/common/oauth2/v2.0/authorize",
		tokenURL: "https://login.microsoftonline.com/common/oauth2/v2.0/token",
		scopes: []string{
			"offline_access",
			"https://outlook.office.com/IMAP.AccessAsUser.All",
			"https://outlook.office.com/SMTP.Send",
		},
		needsSecret: false,
		storesEmail: true,
	},
}

func lookupServiceOAuthPreset(target string) (serviceOAuthPreset, bool) {
	p, ok := serviceOAuthPresets[strings.ToLower(strings.TrimSpace(target))]
	return p, ok
}

type serviceOAuthSecretNames struct {
	emailRefresh    string
	emailSecret     string
	calendarRefresh string
	calendarSecret  string
}

func resolveServiceOAuthSecretNames(preset serviceOAuthPreset, account string) serviceOAuthSecretNames {
	var names serviceOAuthSecretNames
	if preset.storesEmail {
		acct := strings.TrimSpace(account)
		if acct == "" || acct == "default" {
			names.emailRefresh = mailruntime.SecretEmailOAuth2RefreshToken
			names.emailSecret = mailruntime.SecretEmailOAuth2ClientSecret
		} else {
			prefix := "email_" + acct + "_"
			names.emailRefresh = prefix + "oauth2_refresh_token"
			names.emailSecret = prefix + "oauth2_client_secret"
		}
	}
	if preset.storesCalendar {
		names.calendarRefresh = calendarruntime.SecretCalendarOAuth2RefreshToken
		names.calendarSecret = calendarruntime.SecretCalendarOAuth2ClientSecret
	}
	return names
}

type serviceOAuthFlowFunc func(ctx context.Context, cfg oauth.OAuthPKCEConfig) (*oauth.OAuthToken, error)

func runServiceOAuthLogin(
	ctx context.Context,
	preset serviceOAuthPreset,
	clientIDFlag string,
	port int,
	account string,
	readSecret func() (string, error),
	out io.Writer,
	runFlow serviceOAuthFlowFunc,
) error {
	cfg, err := cmdutil.LoadConfig()
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}
	ks, err := openConfiguredKeystore()
	if err != nil {
		return fmt.Errorf("open keystore: %w", err)
	}

	clientID := strings.TrimSpace(clientIDFlag)
	if clientID == "" && preset.storesEmail && cfg.Channels.Email != nil {
		if acct := strings.TrimSpace(account); acct != "" && acct != "default" {
			if a, ok := cfg.Channels.Email.Accounts[acct]; ok {
				clientID = strings.TrimSpace(a.OAuth2ClientID)
			}
		}
		if clientID == "" {
			clientID = strings.TrimSpace(cfg.Channels.Email.OAuth2ClientID)
		}
	}
	if clientID == "" && preset.storesCalendar && cfg.Channels.Calendar != nil {
		clientID = strings.TrimSpace(cfg.Channels.Calendar.OAuth2ClientID)
	}
	if clientID == "" {
		return fmt.Errorf("OAuth client ID is required for %s: pass --client-id or set oauth2_client_id in roboticus.toml", preset.name)
	}

	names := resolveServiceOAuthSecretNames(preset, account)
	clientSecret := ""
	if names.emailSecret != "" {
		clientSecret = strings.TrimSpace(ks.GetOrEmpty(names.emailSecret))
	}
	if clientSecret == "" && names.calendarSecret != "" {
		clientSecret = strings.TrimSpace(ks.GetOrEmpty(names.calendarSecret))
	}
	if clientSecret == "" && preset.needsSecret {
		_, _ = fmt.Fprintf(out, "Enter OAuth client secret for %s: ", preset.name)
		raw, err := readSecret()
		_, _ = fmt.Fprintln(out)
		if err != nil {
			return fmt.Errorf("read client secret: %w", err)
		}
		clientSecret = strings.TrimSpace(raw)
		if clientSecret == "" {
			return fmt.Errorf("OAuth client secret cannot be empty for %s", preset.name)
		}
	}

	if runFlow == nil {
		runFlow = oauth.RunOAuthPKCEFlow
	}
	_, _ = fmt.Fprintf(out, "Starting OAuth PKCE flow for %s...\n", preset.name)
	token, err := runFlow(ctx, oauth.OAuthPKCEConfig{
		AuthURL:         preset.authURL,
		TokenURL:        preset.tokenURL,
		ClientID:        clientID,
		ClientSecret:    clientSecret,
		RedirectPort:    port,
		Scopes:          preset.scopes,
		ExtraAuthParams: preset.extraAuthParams,
	})
	if err != nil {
		return fmt.Errorf("OAuth flow for %s failed: %w", preset.name, err)
	}
	if strings.TrimSpace(token.RefreshToken) == "" {
		return fmt.Errorf("OAuth provider %s did not return a refresh_token; ensure offline access was granted", preset.name)
	}

	if err := persistServiceOAuthSecrets(ks, names, token.RefreshToken, clientSecret); err != nil {
		return err
	}

	_, _ = fmt.Fprintf(out, "OAuth credentials stored in encrypted keystore for %s.\n", preset.name)
	return nil
}

func persistServiceOAuthSecrets(ks *keystore.Keystore, names serviceOAuthSecretNames, refreshToken, clientSecret string) error {
	setIf := func(key, val string) error {
		if key == "" || strings.TrimSpace(val) == "" {
			return nil
		}
		return ks.Set(key, strings.TrimSpace(val))
	}
	for _, kv := range [][2]string{
		{names.emailRefresh, refreshToken},
		{names.emailSecret, clientSecret},
		{names.calendarRefresh, refreshToken},
		{names.calendarSecret, clientSecret},
	} {
		if err := setIf(kv[0], kv[1]); err != nil {
			return fmt.Errorf("store %s in keystore: %w", kv[0], err)
		}
	}
	if err := ks.Save(); err != nil {
		return fmt.Errorf("save keystore: %w", err)
	}
	return nil
}
