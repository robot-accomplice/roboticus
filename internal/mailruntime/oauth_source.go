package mailruntime

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"

	"kopos/internal/core"
	"kopos/internal/oauth"
)

const (
	SecretEmailOAuth2RefreshToken = "email_oauth2_refresh_token"
	SecretEmailOAuth2ClientSecret = "email_oauth2_client_secret"

	// tokenExpirySkew refreshes a token this long before it expires, so it cannot expire
	// between the check and the end of an IMAP poll or an SMTP session.
	tokenExpirySkew = 60 * time.Second
)

// RefreshingTokenSource is the mail.TokenSource for an OAuth2 mailbox (KOP-293 gap 1). It
// keeps the access token in memory, refreshes it with the refresh-token grant when it is
// missing, near expiry or invalidated, and writes a rotated refresh token back to the keystore.
type RefreshingTokenSource struct {
	refresh func(ctx context.Context, refreshToken string) (*oauth.OAuthToken, error)
	persist func(refreshToken string) error
	now     func() time.Time

	mu           sync.Mutex
	refreshToken string
	access       string
	expiresAt    time.Time // zero: the provider sent no expiry; valid until invalidated
}

func newRefreshingTokenSource(tokenURL, clientID, clientSecret, refreshToken string, ks *core.Keystore) *RefreshingTokenSource {
	return &RefreshingTokenSource{
		refresh: func(ctx context.Context, rt string) (*oauth.OAuthToken, error) {
			return oauth.RefreshOAuthTokenWithSecret(ctx, tokenURL, clientID, clientSecret, rt)
		},
		persist:      func(rt string) error { return ks.Set(SecretEmailOAuth2RefreshToken, rt) },
		now:          time.Now,
		refreshToken: refreshToken,
	}
}

// Token returns a live access token, refreshing it first when needed.
func (s *RefreshingTokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.access != "" && (s.expiresAt.IsZero() || s.now().Add(tokenExpirySkew).Before(s.expiresAt)) {
		return s.access, nil
	}
	tok, err := s.refresh(ctx, s.refreshToken)
	if err != nil {
		log.Error().Err(err).Str("event", "mail_oauth_refresh_failed").Msg("mail OAuth2 token refresh failed")
		return "", fmt.Errorf("mail oauth2 refresh: %w", err)
	}
	if tok.AccessToken == "" {
		log.Error().Str("event", "mail_oauth_refresh_failed").Msg("mail OAuth2 token endpoint returned no access_token")
		return "", fmt.Errorf("mail oauth2 refresh: the token endpoint returned no access_token")
	}
	s.access, s.expiresAt = tok.AccessToken, tok.ExpiresAt
	rotated := tok.RefreshToken != "" && tok.RefreshToken != s.refreshToken
	if rotated {
		s.refreshToken = tok.RefreshToken
		if err := s.persist(tok.RefreshToken); err != nil {
			// The new token works for this run. A restart falls back to the old one, which
			// the provider may have retired; the operator must see this.
			log.Error().Err(err).Str("event", "mail_oauth_rotation_persist_failed").
				Msg("mail OAuth2 refresh token rotated but not saved to the keystore")
		}
	}
	log.Info().Str("event", "mail_oauth_refreshed").Time("expires_at", s.expiresAt).
		Bool("rotated", rotated).Msg("mail OAuth2 access token refreshed")
	return s.access, nil
}

// Invalidate drops the cached access token so the next Token call refreshes.
func (s *RefreshingTokenSource) Invalidate() {
	s.mu.Lock()
	s.access, s.expiresAt = "", time.Time{}
	s.mu.Unlock()
}
