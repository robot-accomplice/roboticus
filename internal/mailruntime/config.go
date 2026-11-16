package mailruntime

import (
	"fmt"
	"os"
	"strings"

	"kopos/internal/core"
	"kopos/internal/mail"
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
func ConfigFromCore(emailCfg *core.EmailConfig, ks *core.Keystore) (mail.Config, error) {
	if emailCfg == nil {
		return mail.Config{}, fmt.Errorf("channels.email is not configured")
	}
	cfg := mail.Config{
		FromAddress:    emailCfg.FromAddress,
		SMTPHost:       emailCfg.SMTPHost,
		SMTPPort:       emailCfg.SMTPPort,
		SMTPSecurity:   emailCfg.SMTPSecurity,
		IMAPHost:       emailCfg.IMAPHost,
		IMAPPort:       emailCfg.IMAPPort,
		IMAPSecurity:   emailCfg.IMAPSecurity,
		POP3Host:       emailCfg.POP3Host,
		POP3Port:       emailCfg.POP3Port,
		POP3Security:   emailCfg.POP3Security,
		Username:       emailCfg.Username,
		Password:       secretFromKeystore(ks, SecretEmailPassword),
		AllowedSenders: emailCfg.AllowedSenders,
		DenyOnEmpty:    true,
		PollInterval:   emailCfg.PollIntervalSecs,
	}
	if emailCfg.UseOAuth2 {
		cfg.OAuth2Token = secretFromEnvOrKeystore(emailCfg.OAuth2TokenEnv, ks, SecretEmailOAuth2Token)
		tokenURL, clientID := strings.TrimSpace(emailCfg.OAuth2TokenURL), strings.TrimSpace(emailCfg.OAuth2ClientID)
		if refreshToken := secretFromKeystore(ks, SecretEmailOAuth2RefreshToken); tokenURL != "" && clientID != "" && refreshToken != "" {
			cfg.TokenSource = newRefreshingTokenSource(tokenURL, clientID,
				secretFromKeystore(ks, SecretEmailOAuth2ClientSecret), refreshToken, ks)
		}
	}
	return mail.DefaultConfig(cfg), nil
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

func secretFromEnvOrKeystore(envName string, ks *core.Keystore, keystoreName string) string {
	if envName != "" {
		if value := strings.TrimSpace(os.Getenv(envName)); value != "" {
			return value
		}
	}
	return secretFromKeystore(ks, keystoreName)
}

func secretFromKeystore(ks *core.Keystore, name string) string {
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
