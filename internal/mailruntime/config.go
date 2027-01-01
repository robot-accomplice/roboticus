package mailruntime

import (
	"fmt"
	"os"
	"strings"

	"roboticus/internal/core"
	"roboticus/internal/keystore"
	"roboticus/internal/mail"
)

const (
	SecretEmailPassword    = "email_password"
	SecretEmailOAuth2Token = "email_oauth2_token"

	ProtocolAuto = "auto"
	ProtocolIMAP = "imap"
	ProtocolPOP3 = "pop3"
)

// ConfigFromCore is the single translation seam from operator config and
// keystore-backed secrets into the runtime mail service configuration.
// ConfigFromCore takes no deny-on-empty argument on purpose.
//
// It used to take one as `_ bool` and discard it while hardcoding DenyOnEmpty:false.
// Callers passed security.filesystem.deny_on_empty_allowlist (default TRUE) and it was
// thrown away, so an unset allowed_senders admitted EVERY sender -- mail.Service
// .isSenderAllowed returns !DenyOnEmpty when the allowlist is empty. The assertion that
// locked this in ("mail must not inherit filesystem deny-on-empty policy") and the
// discard itself landed in the same commit, 11993833 "Fix mail smoke receive proof".
//
// That assertion had half a point: a FILESYSTEM path policy has no business governing
// mail senders. The answer is mail's own policy, not the filesystem's, and it fails
// CLOSED: an operator who has not said who may mail the agent has not authorised anyone.
// Inbound mail is additionally capped below owner authority by
// core.ChannelSenderIdentityIsUnauthenticated unless the sender passes authentication
// (channels.email.authserv_id and dkim.enabled).
//
// FOLLOW-UP: there is deliberately no operator escape hatch for "accept mail from
// anyone" -- that would need a mail-specific config key, and adding one to the schema
// (with its CONFIG.md and embedded-pack regeneration) during a release freeze buys more
// risk than it retires. Operators list senders in channels.email.allowed_senders.
func ConfigFromCore(emailCfg *core.EmailConfig, ks *keystore.Keystore) (mail.Config, error) {
	if emailCfg == nil {
		return mail.Config{}, fmt.Errorf("channels.email is not configured")
	}
	cfg, err := AccountConfigFromCore("", primaryAccount(emailCfg), ks)
	if err != nil {
		return mail.Config{}, err
	}
	cfg.AllowedSenders = emailCfg.AllowedSenders
	cfg.DenyOnEmpty = true
	cfg.PollInterval = emailCfg.PollIntervalSecs
	return mail.DefaultConfig(cfg), nil
}

// AccountConfigFromCore builds the connection config for one mail account (KOP-293 gap 2). The
// name "" (or core.EmailPrimaryAccountName) is the primary account. Each account reads only its
// own keystore entries (accountSecretNames), so one mailbox never logs in with another's secret
// and a rotated refresh token is saved under the account that rotated it.
//
// The result has no sender allowlist: the extra accounts serve the mail tools, not the inbound
// channel, which stays on the primary account (ConfigFromCore adds its inbound policy).
func AccountConfigFromCore(name string, acct core.EmailAccountConfig, ks *keystore.Keystore) (mail.Config, error) {
	secrets := accountSecretNames(name)
	cfg := mail.Config{
		FromAddress:  acct.FromAddress,
		SMTPHost:     acct.SMTPHost,
		SMTPPort:     acct.SMTPPort,
		SMTPSecurity: acct.SMTPSecurity,
		IMAPHost:     acct.IMAPHost,
		IMAPPort:     acct.IMAPPort,
		IMAPSecurity: acct.IMAPSecurity,
		POP3Host:     acct.POP3Host,
		POP3Port:     acct.POP3Port,
		POP3Security: acct.POP3Security,
		Username:     acct.Username,
		Password:     secretFromKeystore(ks, secrets.password),
		DenyOnEmpty:  true,
	}
	if acct.UseOAuth2 {
		cfg.OAuth2Token = secretFromEnvOrKeystore(acct.OAuth2TokenEnv, ks, secrets.oauth2Token)
		tokenURL, clientID := strings.TrimSpace(acct.OAuth2TokenURL), strings.TrimSpace(acct.OAuth2ClientID)
		if refreshToken := secretFromKeystore(ks, secrets.refreshToken); tokenURL != "" && clientID != "" && refreshToken != "" {
			cfg.TokenSource = newRefreshingTokenSource(tokenURL, clientID,
				secretFromKeystore(ks, secrets.clientSecret), refreshToken, secrets.refreshToken, ks)
		}
	}
	return mail.DefaultConfig(cfg), nil
}

// mailSecretNames are the keystore entries of one mail account.
type mailSecretNames struct{ password, oauth2Token, refreshToken, clientSecret string }

// accountSecretNames keeps the primary account on its existing key names, so an upgrade needs no
// keystore change, and puts each other account under email_<name>_<secret>. Validation limits a
// name to [a-z0-9_-], so the key is one the operator can type.
func accountSecretNames(name string) mailSecretNames {
	if name == "" || name == core.EmailPrimaryAccountName {
		return mailSecretNames{SecretEmailPassword, SecretEmailOAuth2Token, SecretEmailOAuth2RefreshToken, SecretEmailOAuth2ClientSecret}
	}
	p := "email_" + name + "_"
	return mailSecretNames{p + "password", p + "oauth2_token", p + "oauth2_refresh_token", p + "oauth2_client_secret"}
}

// primaryAccount is the connection part of the top-level [channels.email] table.
func primaryAccount(e *core.EmailConfig) core.EmailAccountConfig {
	return core.EmailAccountConfig{
		IMAPHost: e.IMAPHost, IMAPPort: e.IMAPPort, IMAPSecurity: e.IMAPSecurity,
		POP3Host: e.POP3Host, POP3Port: e.POP3Port, POP3Security: e.POP3Security,
		SMTPHost: e.SMTPHost, SMTPPort: e.SMTPPort, SMTPSecurity: e.SMTPSecurity,
		Username: e.Username, FromAddress: e.FromAddress,
		UseOAuth2: e.UseOAuth2, OAuth2TokenEnv: e.OAuth2TokenEnv,
		OAuth2TokenURL: e.OAuth2TokenURL, OAuth2ClientID: e.OAuth2ClientID,
	}
}

func ForceReceiveProtocol(cfg mail.Config, protocol string) (mail.Config, error) {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "", ProtocolAuto:
		return cfg, nil
	case ProtocolIMAP:
		cfg.POP3Host = ""
		return cfg, nil
	case ProtocolPOP3:
		cfg.IMAPHost = ""
		return cfg, nil
	default:
		return cfg, fmt.Errorf("unsupported mail protocol %q (want auto, imap, or pop3)", protocol)
	}
}

func secretFromEnvOrKeystore(envName string, ks *keystore.Keystore, keystoreName string) string {
	if envName != "" {
		if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
			return value
		}
	}
	return secretFromKeystore(ks, keystoreName)
}

func secretFromKeystore(ks *keystore.Keystore, name string) string {
	if ks == nil || !ks.IsUnlocked() {
		return ""
	}
	if value := ks.GetOrEmpty(name); value != "" {
		return value
	}
	for _, alias := range core.ProviderKeystoreNames(name) {
		if value := ks.GetOrEmpty(alias); value != "" {
			return value
		}
	}
	return ""
}
