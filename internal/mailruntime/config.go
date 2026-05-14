package mailruntime

import (
	"fmt"
	"os"
	"strings"

	"roboticus/internal/core"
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
func ConfigFromCore(emailCfg *core.EmailConfig, denyOnEmpty bool, ks *core.Keystore) (mail.Config, error) {
	if emailCfg == nil {
		return mail.Config{}, fmt.Errorf("channels.email is not configured")
	}
	cfg := mail.Config{
		FromAddress:    emailCfg.FromAddress,
		SMTPHost:       emailCfg.SMTPHost,
		SMTPPort:       emailCfg.SMTPPort,
		IMAPHost:       emailCfg.IMAPHost,
		IMAPPort:       emailCfg.IMAPPort,
		IMAPSecurity:   emailCfg.IMAPSecurity,
		POP3Host:       emailCfg.POP3Host,
		POP3Port:       emailCfg.POP3Port,
		POP3Security:   emailCfg.POP3Security,
		Username:       emailCfg.Username,
		Password:       secretFromKeystore(ks, SecretEmailPassword),
		AllowedSenders: emailCfg.AllowedSenders,
		DenyOnEmpty:    denyOnEmpty,
		PollInterval:   emailCfg.PollIntervalSecs,
	}
	if emailCfg.UseOAuth2 {
		cfg.OAuth2Token = secretFromEnvOrKeystore(emailCfg.OAuth2TokenEnv, ks, SecretEmailOAuth2Token)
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
