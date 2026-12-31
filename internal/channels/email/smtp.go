package email

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"net"
	"net/smtp"
	"net/textproto"
	"strconv"
	"strings"
	"time"

	"github.com/anggasct/aura/internal/platform/fault"
	"github.com/anggasct/aura/internal/platform/secret"
)

const (
	smtpStepTimeout    = 30 * time.Second
	smtpAttemptTimeout = 2 * time.Minute
	smtpPermanentClass = 5
	smtpClassDivisor   = 100
)

type Submission struct {
	From    string
	To      string
	Message []byte
}

type Mailer interface {
	Submit(ctx context.Context, submission *Submission) error
}

type smtpMailer struct {
	address        string
	host           string
	hello          string
	username       string
	password       secret.Reference
	roots          *x509.CertPool
	stepTimeout    time.Duration
	attemptTimeout time.Duration
}

func NewSMTPMailer(account *Account) (Mailer, error) {
	return newSMTPMailer(account, nil)
}

func newSMTPMailer(account *Account, roots *x509.CertPool) (*smtpMailer, error) {
	if account == nil {
		return nil, fault.New(ErrorCodeInvalidArgument, "email account must not be nil")
	}
	password, err := parsePasswordRef(account.SMTP.PasswordRef)
	if err != nil {
		return nil, err
	}
	return &smtpMailer{
		address:        net.JoinHostPort(account.SMTP.Host, strconv.Itoa(account.SMTP.Port)),
		host:           account.SMTP.Host,
		hello:          domainOf(account.Address),
		username:       account.SMTP.Username,
		password:       password,
		roots:          roots,
		stepTimeout:    smtpStepTimeout,
		attemptTimeout: smtpAttemptTimeout,
	}, nil
}

type stepConn struct {
	net.Conn
	timeout time.Duration
}

func (c *stepConn) Read(p []byte) (int, error) {
	if err := c.SetReadDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Read(p)
}

func (c *stepConn) Write(p []byte) (int, error) {
	if err := c.SetWriteDeadline(time.Now().Add(c.timeout)); err != nil {
		return 0, err
	}
	return c.Conn.Write(p)
}

func (m *smtpMailer) Submit(ctx context.Context, submission *Submission) error {
	if submission == nil {
		return fault.New(ErrorCodeInvalidArgument, "submission must not be nil")
	}
	client, done, err := m.signIn(ctx)
	if err != nil {
		return err
	}
	defer done()
	return transfer(client, submission)
}

// CheckSMTP signs in to the submission server without sending anything.
func CheckSMTP(ctx context.Context, account *Account) error {
	mailer, err := newSMTPMailer(account, nil)
	if err != nil {
		return err
	}
	client, done, err := mailer.signIn(ctx)
	if err != nil {
		return err
	}
	defer done()
	_ = client.Quit()
	return nil
}

func (m *smtpMailer) signIn(ctx context.Context) (*smtp.Client, func(), error) {
	password, err := m.password.Resolve()
	if err != nil || strings.TrimSpace(password) == "" {
		return nil, nil, fault.New(ErrorCodeCredentialsUnavailable, "submission password is unavailable")
	}
	call, cancel := context.WithTimeout(ctx, m.attemptTimeout)
	dialer := &net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(call, "tcp", m.address)
	if err != nil {
		cancel()
		return nil, nil, fault.Wrap(ErrorCodeConnectionFailed, "submission server is unreachable", err)
	}
	stop := context.AfterFunc(call, func() { _ = conn.Close() })
	client, err := smtp.NewClient(&stepConn{Conn: conn, timeout: m.stepTimeout}, m.host)
	if err != nil {
		stop()
		cancel()
		_ = conn.Close()
		return nil, nil, classifyCommand(err)
	}
	done := func() {
		_ = client.Close()
		stop()
		cancel()
	}
	if err := m.secure(client, password); err != nil {
		done()
		return nil, nil, err
	}
	return client, done, nil
}

func (m *smtpMailer) secure(client *smtp.Client, password string) error {
	if err := client.Hello(m.hello); err != nil {
		return classifyCommand(err)
	}
	if offered, _ := client.Extension("STARTTLS"); !offered {
		return fault.New(ErrorCodeTLSRequired, "submission server does not offer STARTTLS")
	}
	if err := client.StartTLS(&tls.Config{ServerName: m.host, MinVersion: tls.VersionTLS12, RootCAs: m.roots}); err != nil {
		return classifyTLS(err)
	}
	if state, encrypted := client.TLSConnectionState(); !encrypted || !state.HandshakeComplete {
		return fault.New(ErrorCodeTLSRequired, "submission connection is not encrypted")
	}
	if offered, _ := client.Extension("AUTH"); !offered {
		return fault.New(ErrorCodeLoginRejected, "submission server offers no authentication")
	}
	if err := client.Auth(smtp.PlainAuth("", m.username, password, m.host)); err != nil {
		return classifyAuth(err)
	}
	return nil
}

func transfer(client *smtp.Client, submission *Submission) error {
	if err := client.Mail(submission.From); err != nil {
		return classifyCommand(err)
	}
	if err := client.Rcpt(submission.To); err != nil {
		return classifyCommand(err)
	}
	writer, err := client.Data()
	if err != nil {
		return classifyCommand(err)
	}
	if _, err := writer.Write(submission.Message); err != nil {
		return deliveryAmbiguous("submission outcome is unknown", err)
	}
	if err := writer.Close(); err != nil {
		var reply *textproto.Error
		if errors.As(err, &reply) && reply.Code/smtpClassDivisor == smtpPermanentClass {
			return fault.New(ErrorCodeSubmissionRejected, "submission server rejected the message")
		}
		return deliveryAmbiguous("submission outcome is unknown", nil)
	}
	_ = client.Quit()
	return nil
}

func classifyCommand(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		if reply.Code/smtpClassDivisor == smtpPermanentClass {
			return fault.New(ErrorCodeSubmissionRejected, "submission server refused the command")
		}
		return fault.New(ErrorCodeSubmissionDeferred, "submission server deferred the command")
	}
	return fault.Wrap(ErrorCodeConnectionFailed, "submission connection failed", err)
}

func classifyTLS(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fault.New(ErrorCodeTLSRequired, "submission server refused STARTTLS")
	}
	var unknownAuthority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verification *tls.CertificateVerificationError
	if errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &invalid) || errors.As(err, &verification) {
		return fault.Wrap(ErrorCodeTLSUntrusted, "submission server certificate is not trusted", err)
	}
	return fault.Wrap(ErrorCodeTLSRequired, "submission server did not complete a verified TLS handshake", err)
}

func classifyAuth(err error) error {
	var reply *textproto.Error
	if errors.As(err, &reply) {
		return fault.New(ErrorCodeLoginRejected, "submission server refused the credentials")
	}
	return fault.Wrap(ErrorCodeLoginRejected, "submission authentication did not complete", err)
}
