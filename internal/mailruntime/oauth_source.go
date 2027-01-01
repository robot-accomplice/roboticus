package mailruntime

import (
	"roboticus/internal/keystore"
	"roboticus/internal/oauth"
)

const (
	SecretEmailOAuth2RefreshToken = "email_oauth2_refresh_token"
	SecretEmailOAuth2ClientSecret = "email_oauth2_client_secret"
)

// newTokenSource is a seam: tests capture the refresh token and persist function a mailbox's
// source is built from, because the real token endpoint client refuses loopback test servers.
var newTokenSource = oauth.NewRefreshingTokenSource

// newRefreshingTokenSource builds the mail.TokenSource for an OAuth2 mailbox. A rotated refresh
// token is written to persistKey, the account's own keystore entry.
func newRefreshingTokenSource(tokenURL, clientID, clientSecret, refreshToken, persistKey string, ks *keystore.Keystore) *oauth.RefreshingTokenSource {
	return newTokenSource("mail", tokenURL, clientID, clientSecret, refreshToken,
		func(rt string) error { return ks.Set(persistKey, rt) })
}
