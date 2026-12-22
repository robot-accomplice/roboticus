package mail

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
)

type spySendLedger struct {
	mu     sync.Mutex
	claims int
}

func (s *spySendLedger) ClaimSend(_ context.Context, _, _, _ string) (ClaimStatus, error) {
	s.mu.Lock()
	s.claims++
	s.mu.Unlock()
	return ClaimWon, nil
}

func (s *spySendLedger) RecordOutcome(_ context.Context, _, _, _ string) error { return nil }

// KOP-406: CheckSMTP dials, authenticates (when configured), and quits without
// sending any message or writing any mail_outbox/send-ledger row.
func TestService_CheckSMTP_SucceedsWithoutSendingOrWritingOutbox(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	var (
		mu   sync.Mutex
		cmds []string
	)
	go func() {
		conn, aerr := ln.Accept()
		if aerr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("220 localhost ESMTP ready\r\n"))
		sc := bufio.NewScanner(conn)
		for sc.Scan() {
			line := sc.Text()
			mu.Lock()
			cmds = append(cmds, line)
			mu.Unlock()
			upper := strings.ToUpper(line)
			switch {
			case strings.HasPrefix(upper, "EHLO"):
				_, _ = conn.Write([]byte("250-localhost\r\n250 OK\r\n"))
			case strings.HasPrefix(upper, "QUIT"):
				_, _ = conn.Write([]byte("221 Bye\r\n"))
				return
			default:
				_, _ = conn.Write([]byte("250 OK\r\n"))
			}
		}
	}()

	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)

	ledger := &spySendLedger{}
	svc := NewService(Config{
		SMTPHost:     host,
		SMTPPort:     port,
		SMTPSecurity: SecurityAuto,
	})
	svc.SetSendLedger(ledger)

	res, err := svc.CheckSMTP(context.Background())
	if err != nil {
		t.Fatalf("CheckSMTP: %v (res=%+v)", err, res)
	}
	if !res.OK || res.Host != host || res.Port != port || res.Security != SecurityPlain {
		t.Fatalf("unexpected CheckSMTP result: %+v", res)
	}
	if ledger.claims != 0 {
		t.Fatalf("CheckSMTP must not write to the send ledger/outbox, got %d claims", ledger.claims)
	}

	mu.Lock()
	defer mu.Unlock()
	sawQuit := false
	for _, c := range cmds {
		u := strings.ToUpper(c)
		if strings.HasPrefix(u, "MAIL FROM") || strings.HasPrefix(u, "RCPT TO") || u == "DATA" {
			t.Fatalf("CheckSMTP sent a mail-delivery command: %q", c)
		}
		if strings.HasPrefix(u, "QUIT") {
			sawQuit = true
		}
	}
	if !sawQuit {
		t.Fatalf("CheckSMTP did not send QUIT; saw commands: %v", cmds)
	}
}

func TestService_CheckSMTP_ReportsExactTransportError(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	_ = ln.Close() // closed port guarantees dial failure

	svc := NewService(Config{
		SMTPHost:     host,
		SMTPPort:     port,
		SMTPSecurity: SecurityStartTLS,
	})
	res, err := svc.CheckSMTP(context.Background())
	if err == nil {
		t.Fatalf("expected transport error on closed port, got ok: %+v", res)
	}
	if res.OK {
		t.Fatal("expected OK=false on transport failure")
	}
	if res.Host != host || res.Port != port || res.Security != SecurityStartTLS {
		t.Fatalf("failed result must still report host/port/security, got %+v", res)
	}
	if !strings.Contains(res.Error, "dial:") {
		t.Fatalf("expected exact dial error in result, got %q", res.Error)
	}
}
