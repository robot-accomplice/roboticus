package mail

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/textproto"
)

// settingsFailure marks a send failure that comes from the mail settings, not from the server or
// the network. The same settings fail the same way on every retry.
type settingsFailure struct{ err error }

func (e settingsFailure) Error() string { return e.err.Error() }
func (e settingsFailure) Unwrap() error { return e.err }

// clientAuthRefusal marks an auth error that net/smtp raised itself, without a server reply and
// without a network failure: for example "unencrypted connection", where the client will not send
// the password on a connection it does not know is TLS. Nothing on the server changes that.
func clientAuthRefusal(err error) error {
	var reply *textproto.Error
	var netErr net.Error
	if errors.As(err, &reply) || errors.As(err, &netErr) || errors.Is(err, io.EOF) {
		return err
	}
	return settingsFailure{err}
}

// permanentSendFailure reports whether a failure before DATA will fail again on a retry: an SMTP
// 5xx reply, a certificate or TLS-mode error, or a settings failure. A 4xx reply (greylisting,
// a busy server) and a network failure are transient, and a retry can succeed.
func permanentSendFailure(err error) bool {
	var settings settingsFailure
	if errors.As(err, &settings) {
		return true
	}
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return reply.Code >= smtpPermanentReplyMin
	}
	var certVerify *tls.CertificateVerificationError
	var unknownCA x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var tlsMode tls.RecordHeaderError
	return errors.As(err, &certVerify) || errors.As(err, &unknownCA) || errors.As(err, &hostname) ||
		errors.As(err, &invalid) || errors.As(err, &tlsMode)
}

// smtpPermanentReplyMin is the first SMTP reply code of the permanent-failure class (RFC 5321 4.2.1).
const smtpPermanentReplyMin = 500
