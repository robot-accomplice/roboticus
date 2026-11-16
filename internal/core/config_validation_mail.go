package core

import (
	"fmt"
	"maps"
	"slices"
)

// validateEmailAccounts checks each channels.email.accounts entry: its name, then its
// transport security values. Names are checked in sorted order so the error is stable.
func validateEmailAccounts(accounts map[string]EmailAccountConfig) error {
	for _, name := range slices.Sorted(maps.Keys(accounts)) {
		if name == EmailPrimaryAccountName {
			return fmt.Errorf("%w: channels.email.accounts name %q is reserved for the primary account", ErrConfig, name)
		}
		if !emailAccountNamePattern.MatchString(name) {
			return fmt.Errorf("%w: channels.email.accounts name %q must match %s", ErrConfig, name, emailAccountNamePattern)
		}
		acct := accounts[name]
		for key, value := range map[string]string{
			"imap_security": acct.IMAPSecurity, "smtp_security": acct.SMTPSecurity, "pop3_security": acct.POP3Security,
		} {
			if !validMailSecurity(value) {
				return fmt.Errorf("%w: channels.email.accounts.%s.%s must be one of auto, tls, plain, starttls, got %q", ErrConfig, name, key, value)
			}
		}
	}
	return nil
}
