package oauth

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// tokenExpirySkew refreshes a token this long before it expires, so it cannot expire
// between the check and the end of an IMAP poll, an SMTP session or a CalDAV request.
const tokenExpirySkew = 60 * time.Second

// RefreshingTokenSource supplies an OAuth2 access token to a long-running channel: a mailbox
// (KOP-293 gap 1) or a CalDAV calendar. It keeps the access token in memory, refreshes it with
// the refresh-token grant when it is missing, near expiry or invalidated, and hands a rotated
// refresh token to persist.
type RefreshingTokenSource struct {
	label   string // the channel, as the prefix of its log events: "mail" logs mail_oauth_refreshed
	refresh func(ctx context.Context, refreshToken string) (*OAuthToken, error)
	persist func(refreshToken string) error
	now     func() time.Time

	mu           sync.Mutex
	refreshToken string
	access       string
	expiresAt    time.Time // zero: the provider sent no expiry; valid until invalidated
}

// NewRefreshingTokenSource builds the source. persist receives each rotated refresh token and
// must store it where the next boot reads it; a provider may retire the old one at rotation.
func NewRefreshingTokenSource(label, tokenURL, clientID, clientSecret, refreshToken string, persist func(string) error) *RefreshingTokenSource {
	return &RefreshingTokenSource{
		label: label,
		refresh: func(ctx context.Context, rt string) (*OAuthToken, error) {
			return RefreshOAuthTokenWithSecret(ctx, tokenURL, clientID, clientSecret, rt)
		},
		persist:      persist,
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
		log.Error().Err(err).Str("event", s.label+"_oauth_refresh_failed").Msg(s.label + " OAuth2 token refresh failed")
		return "", fmt.Errorf("%s oauth2 refresh: %w", s.label, err)
	}
	if tok.AccessToken == "" {
		log.Error().Str("event", s.label+"_oauth_refresh_failed").Msg(s.label + " OAuth2 token endpoint returned no access_token")
		return "", fmt.Errorf("%s oauth2 refresh: the token endpoint returned no access_token", s.label)
	}
	s.access, s.expiresAt = tok.AccessToken, tok.ExpiresAt
	rotated := tok.RefreshToken != "" && tok.RefreshToken != s.refreshToken
	if rotated {
		s.refreshToken = tok.RefreshToken
		if err := s.persist(tok.RefreshToken); err != nil {
			// The new token works for this run. A restart falls back to the old one, which
			// the provider may have retired; the operator must see this.
			log.Error().Err(err).Str("event", s.label+"_oauth_rotation_persist_failed").
				Msg(s.label + " OAuth2 refresh token rotated but not saved")
		}
	}
	log.Info().Str("event", s.label+"_oauth_refreshed").Time("expires_at", s.expiresAt).
		Bool("rotated", rotated).Msg(s.label + " OAuth2 access token refreshed")
	return s.access, nil
}

// Invalidate drops the cached access token so the next Token call refreshes.
func (s *RefreshingTokenSource) Invalidate() {
	s.mu.Lock()
	s.access, s.expiresAt = "", time.Time{}
	s.mu.Unlock()
}
