package mailsim

import (
	"bufio"
	"fmt"
	"net"
	"strings"
	"sync"
)

// SMTPServer is a fake SMTP server. It answers only the command sequence the
// stdlib net/smtp client issues from internal/mail.Service.smtpSend: EHLO,
// optional AUTH PLAIN, MAIL FROM, RCPT TO, DATA, QUIT.
//
// It speaks plain text only. The engine config must set
// channels.email.smtp_security = "plain", and the port must not be one that
// implicitTLSEnabledForEndpoint treats as implicit TLS.
type SMTPServer struct {
	mb       *Mailbox
	listener net.Listener
	wg       sync.WaitGroup
}

// ListenSMTP starts a fake SMTP server on 127.0.0.1. Port 0 selects a free
// port, which Addr then reports.
func ListenSMTP(mb *Mailbox, port int) (*SMTPServer, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, fmt.Errorf("listen smtp: %w", err)
	}
	s := &SMTPServer{mb: mb, listener: ln}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Addr is the bound address, host:port.
func (s *SMTPServer) Addr() string { return s.listener.Addr().String() }

// Port is the bound TCP port.
func (s *SMTPServer) Port() int { return s.listener.Addr().(*net.TCPAddr).Port }

// Close stops the listener and waits for the open connections to finish.
func (s *SMTPServer) Close() error {
	err := s.listener.Close()
	s.wg.Wait()
	return err
}

func (s *SMTPServer) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return // the listener is closed
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			defer func() { _ = conn.Close() }()
			s.handle(conn)
		}()
	}
}

// smtpSession is the per-connection envelope state.
type smtpSession struct {
	from string
	to   []string
}

func (s *SMTPServer) handle(conn net.Conn) {
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	write := func(format string, args ...any) bool {
		if _, err := fmt.Fprintf(w, format+"\r\n", args...); err != nil {
			return false
		}
		return w.Flush() == nil
	}

	if !write("220 mailsim ESMTP ready") {
		return
	}

	var sess smtpSession
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		verb, rest := splitSMTPCommand(line)

		switch verb {
		case "EHLO", "HELO":
			// The client reads the 250- continuation lines to learn the
			// extensions. AUTH is advertised so smtp.Client.Auth is allowed to
			// run; the engine only calls it when a username is configured.
			if !write("250-mailsim\r\n250-AUTH PLAIN\r\n250 8BITMIME") {
				return
			}
		case "AUTH":
			// Any credential is accepted. The simulator exists so a test needs
			// no real account, and checking a made-up password proves nothing.
			if !write("235 2.7.0 accepted") {
				return
			}
		case "MAIL":
			sess = smtpSession{from: addressFromParameter(rest)}
			if !write("250 2.1.0 sender ok") {
				return
			}
		case "RCPT":
			addr := addressFromParameter(rest)
			if f, ok := s.mb.FailureFor(addr); ok && f.Step == StepRcpt {
				if !write("%d scripted failure for %s", f.Code, addr) {
					return
				}
				continue
			}
			sess.to = append(sess.to, addr)
			if !write("250 2.1.5 recipient ok") {
				return
			}
		case "DATA":
			if !write("354 end with <CRLF>.<CRLF>") {
				return
			}
			payload, derr := readSMTPData(r)
			if derr != nil {
				return
			}
			if f, ok := s.failureForAny(sess.to, StepData); ok {
				if !write("%d scripted failure at data", f.Code) {
					return
				}
				sess = smtpSession{}
				continue
			}
			s.record(sess, payload)
			sess = smtpSession{}
			if !write("250 2.0.0 accepted") {
				return
			}
		case "RSET":
			sess = smtpSession{}
			if !write("250 2.0.0 reset") {
				return
			}
		case "NOOP":
			if !write("250 2.0.0 ok") {
				return
			}
		case "QUIT":
			_ = write("221 2.0.0 bye")
			return
		default:
			if !write("500 5.5.1 unrecognised command %q", verb) {
				return
			}
		}
	}
}

// failureForAny reports the first scripted failure among the recipients of one
// message. A single DATA block covers every accepted recipient, so one scripted
// recipient fails the whole message.
func (s *SMTPServer) failureForAny(recipients []string, step string) (Failure, bool) {
	for _, addr := range recipients {
		if f, ok := s.mb.FailureFor(addr); ok && f.Step == step {
			return f, true
		}
	}
	return Failure{}, false
}

func (s *SMTPServer) record(sess smtpSession, payload string) {
	headers, body := splitHeaders(payload)
	for _, to := range sess.to {
		s.mb.Record(Message{
			From:    sess.from,
			To:      to,
			Subject: headers["subject"],
			Body:    body,
			Raw:     payload,
		})
	}
}

// readSMTPData reads the message payload up to the "." terminator line and
// undoes the client's dot stuffing.
func readSMTPData(r *bufio.Reader) (string, error) {
	var b strings.Builder
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		line = strings.TrimRight(line, "\r\n")
		if line == "." {
			return b.String(), nil
		}
		b.WriteString(strings.TrimPrefix(line, "."))
		b.WriteString("\n")
	}
}

// splitSMTPCommand returns the upper-case verb and the rest of the line.
func splitSMTPCommand(line string) (verb, rest string) {
	verb, rest, _ = strings.Cut(strings.TrimSpace(line), " ")
	return strings.ToUpper(verb), strings.TrimSpace(rest)
}

// addressFromParameter pulls the address out of "FROM:<a@b.c>" or "TO:<a@b.c>".
func addressFromParameter(rest string) string {
	if _, after, found := strings.Cut(rest, ":"); found {
		rest = after
	}
	rest = strings.TrimSpace(rest)
	// Drop any ESMTP parameters that follow the address.
	if i := strings.IndexByte(rest, ' '); i >= 0 {
		rest = rest[:i]
	}
	return strings.Trim(rest, "<>")
}

// splitHeaders separates the RFC 5322 header block from the body and returns
// the headers keyed by lower-case name.
func splitHeaders(payload string) (map[string]string, string) {
	headers := map[string]string{}
	head, body, found := strings.Cut(payload, "\n\n")
	if !found {
		head, body = payload, ""
	}
	for _, line := range strings.Split(head, "\n") {
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		headers[strings.ToLower(strings.TrimSpace(name))] = strings.TrimSpace(value)
	}
	return headers, body
}
