package mail

import (
	"context"
	"errors"
	"fmt"
	"net/smtp"
)

// oauthToken returns the bearer token for XOAUTH2, or "" for a password account. A
// TokenSource wins over the static OAuth2Token: it can refresh, the static token cannot.
func (s *Service) oauthToken(ctx context.Context) (string, error) {
	if s.cfg.TokenSource != nil {
		tok, err := s.cfg.TokenSource.Token(ctx)
		if err != nil {
			return "", fmt.Errorf("oauth2 token: %w", err)
		}
		return tok, nil
	}
	return s.cfg.OAuth2Token, nil
}

// usesOAuth reports whether the account signs in with XOAUTH2.
func (s *Service) usesOAuth() bool {
	return s.cfg.TokenSource != nil || s.cfg.OAuth2Token != ""
}

// invalidateOAuthToken drops the cached token after the server rejected it. A revoked
// token fails long before its expiry, so without this the account stays locked out
// until the old expiry passes.
func (s *Service) invalidateOAuthToken() {
	if s.cfg.TokenSource != nil {
		s.cfg.TokenSource.Invalidate()
	}
}

// xoauth2Auth is SMTP AUTH XOAUTH2 (Google and Microsoft). net/smtp has no XOAUTH2.
type xoauth2Auth struct {
	username, token, host string
}

func (a *xoauth2Auth) Start(server *smtp.ServerInfo) (string, []byte, error) {
	// Same rule as net/smtp PlainAuth: a bearer token is a credential, so it goes only
	// over TLS, or to localhost (a local bridge or the simulator).
	if !server.TLS && !isLocalhost(server.Name) {
		return "", nil, errors.New("smtp xoauth2: refusing to send the token over a connection without TLS")
	}
	if server.Name != a.host {
		return "", nil, errors.New("smtp xoauth2: wrong host name")
	}
	return "XOAUTH2", []byte(xoauth2SASL(a.username, a.token)), nil
}

// Next answers the server's error challenge. After a rejected token the server sends a
// 334 with a JSON reason and waits for an empty reply before it sends the final 535.
func (a *xoauth2Auth) Next(_ []byte, more bool) ([]byte, error) {
	if more {
		return []byte{}, nil
	}
	return nil, nil
}

func isLocalhost(name string) bool {
	return name == "localhost" || name == "127.0.0.1" || name == "::1"
}
