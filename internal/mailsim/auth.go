package mailsim

import (
	"bufio"
	"encoding/base64"
	"fmt"
	"strings"
)

// xoauth2Failure is the challenge Google sends after a rejected XOAUTH2 token.
var xoauth2Failure = base64.StdEncoding.EncodeToString([]byte(`{"status":"401","schemes":"bearer","scope":"https://mail.google.com/"}`))

// RequireBearer makes IMAP and SMTP accept only XOAUTH2 with this user and token, and
// refuse a password. Without it any credential is accepted.
func (m *Mailbox) RequireBearer(user, token string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.bearer = base64.StdEncoding.EncodeToString(fmt.Appendf(nil, "user=%s\x01auth=Bearer %s\x01\x01", user, token))
}

func (m *Mailbox) bearerRequired() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bearer != ""
}

// acceptsXOAuth2 reports whether the base64 initial response is the required one.
func (m *Mailbox) acceptsXOAuth2(initial string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.bearer == "" || initial == m.bearer
}

// authenticate answers IMAP AUTHENTICATE. Only XOAUTH2 with an initial response
// (RFC 4959) is supported; that is what the engine sends. A rejected token gets the
// "+" challenge real servers send, and the NO comes only after the client's empty reply.
func (c *imapConn) authenticate(tag, args string) bool {
	mech, initial := splitIMAPCommand(args)
	if !strings.EqualFold(mech, "XOAUTH2") {
		if c.mb.bearerRequired() {
			return c.write("%s NO this mailbox accepts only XOAUTH2", tag)
		}
		return c.write("%s OK authenticated", tag)
	}
	if c.mb.acceptsXOAuth2(strings.TrimSpace(initial)) {
		return c.write("%s OK authenticated", tag)
	}
	if !c.write("+ %s", xoauth2Failure) {
		return false
	}
	if _, err := c.r.ReadString('\n'); err != nil {
		return false
	}
	return c.write("%s NO [AUTHENTICATIONFAILED] invalid credentials", tag)
}

// auth answers SMTP AUTH. It returns false when the connection must close.
func (s *SMTPServer) auth(r *bufio.Reader, write func(string, ...any) bool, rest string) bool {
	mech, initial, _ := strings.Cut(strings.TrimSpace(rest), " ")
	if !strings.EqualFold(mech, "XOAUTH2") {
		if s.mb.bearerRequired() {
			return write("535 5.7.8 this mailbox accepts only XOAUTH2")
		}
		return write("235 2.7.0 accepted")
	}
	if s.mb.acceptsXOAuth2(strings.TrimSpace(initial)) {
		return write("235 2.7.0 accepted")
	}
	if !write("334 %s", xoauth2Failure) {
		return false
	}
	if _, err := r.ReadString('\n'); err != nil {
		return false
	}
	return write("535 5.7.8 username and password not accepted")
}
