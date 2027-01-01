package mailsim

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"roboticus/internal/mail"
)

// scriptedSource hands out tokens in order. Invalidate moves to the next one, as a
// refresh after a rejected token does in oauth.RefreshingTokenSource.
type scriptedSource struct {
	mu          sync.Mutex
	tokens      []string
	err         error
	invalidated int
}

func (s *scriptedSource) Token(context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return "", s.err
	}
	return s.tokens[0], nil
}

func (s *scriptedSource) Invalidate() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidated++
	if len(s.tokens) > 1 {
		s.tokens = s.tokens[1:]
	}
}

func oauthService(imapPort, smtpPort int, src mail.TokenSource) *mail.Service {
	return mail.NewService(mail.Config{
		FromAddress:    "assistant@example.com",
		IMAPHost:       "127.0.0.1",
		IMAPPort:       imapPort,
		IMAPSecurity:   mail.SecurityPlain,
		SMTPHost:       "127.0.0.1",
		SMTPPort:       smtpPort,
		SMTPSecurity:   mail.SecurityPlain,
		Username:       "assistant@example.com",
		TokenSource:    src,
		AllowedSenders: []string{"zack@example.com"},
	})
}

// A revoked token fails at AUTHENTICATE long before its expiry. The failed poll must
// invalidate the token, so the next poll presents a fresh one and gets the mail. The
// server's "+" challenge after the failure must not hang the client.
func TestXOAuth2PollInvalidatesARejectedTokenAndTheNextPollRecovers(t *testing.T) {
	mb := NewMailbox()
	mb.RequireBearer("assistant@example.com", "fresh")
	mb.Inject("zack@example.com", "Board pack", "Please review.")
	srv, err := ListenIMAP(mb, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	src := &scriptedSource{tokens: []string{"revoked", "fresh"}}
	svc := oauthService(srv.Port(), 0, src)

	opts := mail.PollOptions{IMAPSearch: mail.IMAPSearchUnseen, MarkSeen: true}
	if _, err := svc.PollOnceWithOptions(context.Background(), opts); err == nil {
		t.Fatal("poll with a revoked token succeeded, want an auth failure")
	}
	if src.invalidated != 1 {
		t.Fatalf("Invalidate called %d times after the auth failure, want 1", src.invalidated)
	}
	report, err := svc.PollOnceWithOptions(context.Background(), opts)
	if err != nil {
		t.Fatalf("poll with the fresh token: %v", err)
	}
	if report.Delivered != 1 {
		t.Fatalf("delivered %d, want the 1 inbox message", report.Delivered)
	}
}

// Before this change an OAuth2 account sent an empty password with AUTH PLAIN, so it
// could not send at all. Send must use AUTH XOAUTH2 with the current token, and a
// rejected token must be classed not-accepted (nothing went out), so send_email may retry.
func TestXOAuth2SendUsesTheBearerTokenAndRecoversFromARejectedOne(t *testing.T) {
	mb := NewMailbox()
	mb.RequireBearer("assistant@example.com", "fresh")
	srv, err := ListenSMTP(mb, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	src := &scriptedSource{tokens: []string{"revoked", "fresh"}}
	svc := oauthService(0, srv.Port(), src)
	msg := mail.OutboundMessage{To: "zack@example.com", Body: "Reviewed.", Metadata: map[string]any{"subject": "Re: Board pack"}}

	err = svc.Send(context.Background(), msg)
	if !errors.Is(err, mail.ErrSendNotAccepted) {
		t.Fatalf("send with a revoked token: err = %v, want ErrSendNotAccepted", err)
	}
	if len(mb.Sent()) != 0 {
		t.Fatal("a message went out on a rejected token")
	}
	if src.invalidated != 1 {
		t.Fatalf("Invalidate called %d times after the auth failure, want 1", src.invalidated)
	}
	if err := svc.Send(context.Background(), msg); err != nil {
		t.Fatalf("send with the fresh token: %v", err)
	}
	if len(mb.Sent()) != 1 {
		t.Fatalf("sent %d, want 1", len(mb.Sent()))
	}
}

// A refresh failure (for example invalid_grant after the user revoked access) must reach
// the caller with the provider's reason, not a generic auth error.
func TestXOAuth2RefreshFailureIsSurfaced(t *testing.T) {
	mb := NewMailbox()
	mb.RequireBearer("assistant@example.com", "fresh")
	srv, err := ListenIMAP(mb, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	src := &scriptedSource{err: errors.New("mail oauth2 refresh: invalid_grant")}
	svc := oauthService(srv.Port(), 0, src)

	_, err = svc.PollOnceWithOptions(context.Background(), mail.PollOptions{IMAPSearch: mail.IMAPSearchUnseen})
	if err == nil || !strings.Contains(err.Error(), "invalid_grant") {
		t.Fatalf("err = %v, want the refresh failure with invalid_grant", err)
	}
}

// With RequireBearer set, a password login must fail. Otherwise a test could pass on the
// password path and prove nothing about XOAUTH2.
func TestRequireBearerRefusesPasswordLogin(t *testing.T) {
	mb := NewMailbox()
	mb.RequireBearer("assistant@example.com", "fresh")
	_, svc := startIMAP(t, mb, nil)
	if _, err := svc.PollOnceWithOptions(context.Background(), mail.PollOptions{IMAPSearch: mail.IMAPSearchUnseen}); err == nil {
		t.Fatal("password LOGIN succeeded against a bearer-only mailbox")
	}
}
