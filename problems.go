package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"time"
)

// Problem is a failure explained in plain words. Detail holds the original
// message (often the mail server's own words) for anyone who wants it.
type Problem struct {
	Kind   string `json:"kind"`
	Plain  string `json:"plain"`
	Detail string `json:"detail"`
	// Retry says whether to keep trying automatically, and how soon.
	Retry      bool          `json:"-"`
	RetryAfter time.Duration `json:"-"`
	// Quiet problems (a dropped connection) are not shown as a warning
	// unless they last for a while.
	Quiet bool `json:"-"`
	// Stopped means Libre Mail Tray is no longer trying by itself: the
	// problem needs the person (a wrong password), or it lasted a whole day.
	Stopped bool `json:"stopped"`
	// GaveUp means it stopped after a whole day of failed tries.
	GaveUp bool `json:"gaveUp"`
}

// Stages of a connection, so an error can be explained by where it happened.
const (
	stageConnect = "connect"
	stageLogin   = "login"
	stageSession = "session"
)

type stageError struct {
	stage string
	err   error
}

func (e *stageError) Error() string { return e.err.Error() }
func (e *stageError) Unwrap() error { return e.err }

func atStage(stage string, err error) error {
	if err == nil {
		return nil
	}
	var se *stageError
	if errors.As(err, &se) {
		return err
	}
	return &stageError{stage, err}
}

var errNoSTARTTLS = errors.New("server does not offer STARTTLS")

// Words that mail servers use when one login has too many connections open.
var connectionLimitWords = []string{
	"maximum number of connections",
	"too many simultaneous connections",
	"too many connections",
	"too many concurrent",
	"connection limit",
	"[limit]",
	"mail_max_userip_connections",
}

// Words a mail server uses when it cannot log anyone in right now, for
// example during maintenance. Dovecot (used by Riseup and many others) says
// "[UNAVAILABLE] Account is temporarily unavailable."
var temporaryLoginWords = []string{
	"[unavailable]", "temporarily unavailable", "temporary failure", "try again later",
	"try later", "[inuse]", "[serverbug]", "service unavailable", "server is busy",
	"internal error", "timed out",
}

// Words that mean the user name or password was wrong.
var loginWords = []string{
	"authenticationfailed", "authentication failed", "invalid credentials",
	"login failed", "incorrect", "invalid login", "bad credentials",
	"authorizationfailed", "logon failure", "[auth]", "bad username", "bad password",
	"wrong password", "invalid user", "invalid password", "unknown user",
}

func explain(err error, a *Account) *Problem {
	if err == nil {
		return nil
	}
	detail := err.Error()
	lower := strings.ToLower(detail)
	stage := ""
	var se *stageError
	if errors.As(err, &se) {
		stage = se.stage
	}
	server := fmt.Sprintf("“%s”", a.Host)

	p := func(kind, plain string, retry bool, after time.Duration) *Problem {
		return &Problem{Kind: kind, Plain: plain, Detail: detail, Retry: retry, RetryAfter: after}
	}

	if errors.Is(err, errNoPassword) {
		detail = ""
		return p("password-missing", "No password is saved for this account. Click Edit and enter it.", false, 0)
	}
	var ke *keyringError
	if errors.As(err, &ke) {
		return p("keyring", "The system's password store could not be opened, so Libre Mail Tray cannot read this account's password. If your password store is locked, unlock it. Libre Mail Tray will try again in a few minutes.", true, 3*time.Minute)
	}
	for _, w := range connectionLimitWords {
		if strings.Contains(lower, w) {
			return p("too-many-connections", "The mail server refused the connection because too many programs are already connected to this mailbox. Close one of them, or ask your mail provider to raise the limit. Libre Mail Tray will try again in a few minutes.", true, 5*time.Minute)
		}
	}
	if stage == stageLogin {
		for _, w := range loginWords {
			if strings.Contains(lower, w) {
				return p("login", "The mail server rejected the user name or password for this account. Click Edit to check them. Libre Mail Tray will not try again until you save the account, because repeated failed logins can lock it.", false, 0)
			}
		}
		if strings.Contains(lower, "logindisabled") || strings.Contains(lower, "plaintext") || strings.Contains(lower, "privacyrequired") {
			return p("login-disabled", "The mail server does not allow logging in over this connection. Click Edit and choose SSL/TLS or STARTTLS as the security setting.", false, 0)
		}
		for _, w := range temporaryLoginWords {
			if strings.Contains(lower, w) {
				// The server is fine with the password but cannot log anyone
				// in at the moment. Short outages pass without a warning.
				return quiet(p("unavailable", "The mail server cannot log this account in right now. This is a problem on the mail server's side, and your password is not affected. Libre Mail Tray will keep trying, less often as time passes, and connect again automatically.", true, 0))
			}
		}
		// An answer that names no known cause: try again now and then, but
		// rarely enough that a wrong password cannot lock the account.
		return p("login-other", "The mail server did not accept the login for this account, and its answer (shown below) does not say whether the password is wrong. Libre Mail Tray will try again in half an hour and then once an hour. If this continues, click Edit to check the user name and password.", true, 30*time.Minute)
	}
	if errors.Is(err, errNoSTARTTLS) {
		return p("no-starttls", fmt.Sprintf("The server %s does not offer STARTTLS on port %d. Try SSL/TLS on port 993 instead.", server, a.Port), false, 0)
	}

	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		if dnsErr.IsNotFound {
			return p("unknown-server", fmt.Sprintf("No mail server was found at the name %s. Click Edit to check the server name. If it is correct, the internet connection may be down, and Libre Mail Tray will keep trying.", server), true, 2*time.Minute)
		}
		return quiet(p("offline", "Libre Mail Tray cannot reach the internet right now. It will keep trying and connect again automatically.", true, 0))
	}

	var unknownCA x509.UnknownAuthorityError
	var hostErr x509.HostnameError
	var invalid x509.CertificateInvalidError
	var verifyErr *tls.CertificateVerificationError
	switch {
	case errors.As(err, &hostErr):
		return p("certificate", fmt.Sprintf("The security certificate of %s belongs to a different server name, so Libre Mail Tray did not send your password. Check the server name; your mail provider's help pages list the exact one to use.", server), true, 10*time.Minute)
	case errors.As(err, &invalid) && invalid.Reason == x509.Expired:
		return p("certificate", fmt.Sprintf("The security certificate of %s has expired, so Libre Mail Tray did not send your password. This is a problem on the mail server's side; your mail provider needs to renew it.", server), true, 10*time.Minute)
	case errors.As(err, &unknownCA), errors.As(err, &invalid), errors.As(err, &verifyErr):
		return p("certificate", fmt.Sprintf("The security certificate of %s could not be verified, so Libre Mail Tray did not send your password. Check the server name, and make sure the computer's date and time are correct.", server), true, 10*time.Minute)
	}
	var recErr tls.RecordHeaderError
	if errors.As(err, &recErr) || strings.Contains(lower, "first record does not look like a tls handshake") {
		return p("not-tls", fmt.Sprintf("The server %s did not answer with an encrypted connection on port %d. If you use port 143, choose STARTTLS as the security setting; for SSL/TLS, the port is usually 993.", server, a.Port), false, 0)
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return p("refused", fmt.Sprintf("The server %s did not accept a connection on port %d. Check the port number and the security setting: SSL/TLS normally uses port 993, and STARTTLS uses port 143.", server, a.Port), true, 2*time.Minute)
	}
	var netErr net.Error
	if errors.Is(err, syscall.ENETUNREACH) || errors.Is(err, syscall.EHOSTUNREACH) ||
		(errors.As(err, &netErr) && netErr.Timeout()) {
		if stage == stageConnect {
			return quiet(p("offline", fmt.Sprintf("Libre Mail Tray cannot reach the mail server %s right now. Usually this means the internet connection is down. It will keep trying.", server), true, 0))
		}
		return quiet(p("dropped", "The connection to the mail server was lost. Libre Mail Tray is reconnecting.", true, 0))
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) || errors.Is(err, net.ErrClosed) ||
		strings.Contains(lower, "connection closed") || strings.Contains(lower, "use of closed network connection") {
		return quiet(p("dropped", "The connection to the mail server was lost. Libre Mail Tray is reconnecting.", true, 0))
	}
	if stage == stageConnect {
		return p("connect", fmt.Sprintf("Libre Mail Tray could not connect to %s. The details below may say why. It will keep trying.", server), true, time.Minute)
	}
	return p("other", "Something went wrong while talking to the mail server. Libre Mail Tray will reconnect and try again. The server's own words are shown below.", true, time.Minute)
}

func quiet(p *Problem) *Problem {
	p.Quiet = true
	return p
}

// folderMissing reports whether a SELECT/EXAMINE failure means the folder is gone.
func folderMissing(err error) bool {
	l := strings.ToLower(err.Error())
	for _, w := range []string{"nonexistent", "doesn't exist", "does not exist", "not exist", "no such mailbox", "unknown mailbox", "mailbox not found", "not found"} {
		if strings.Contains(l, w) {
			return true
		}
	}
	return false
}

// retryDelay grows the pause after repeated quiet failures: 5 s, 15 s, 30 s,
// 1 min, 2 min, then 5 min.
// The waits between tries while a problem lasts: one quick try for a
// passing hiccup, then slower and slower, and then once an hour. A problem
// with a longer wait of its own (RetryAfter) never waits less than that.
var retrySteps = []time.Duration{5 * time.Second, 2 * time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour}

// After a whole day of failed tries, Libre Mail Tray stops trying by itself.
var giveUpAfter = 24 * time.Hour

// How long a quiet problem lasts before it shows as a warning. Longer than
// the second wait, so a short outage passes without a warning.
var quietFor = 3 * time.Minute

func retryDelay(p *Problem, attempt int) time.Duration {
	if attempt < 0 {
		attempt = 0
	}
	if attempt >= len(retrySteps) {
		attempt = len(retrySteps) - 1
	}
	d := retrySteps[attempt]
	if p.RetryAfter > d {
		d = p.RetryAfter
	}
	return d
}

// stopped marks a problem as one Libre Mail Tray no longer retries by
// itself. gaveUp says it stopped after a day of failed tries.
func stopped(p *Problem, gaveUp bool) *Problem {
	q := *p
	q.Retry, q.Quiet, q.Stopped, q.GaveUp = false, false, true, gaveUp
	if gaveUp {
		q.Plain = gaveUpWords(p)
	}
	return &q
}

func gaveUpWords(p *Problem) string {
	return "Libre Mail Tray tried to connect to this account for a whole day without success, so it has stopped trying. " +
		"The last answer was: " + strings.TrimSuffix(firstSentence(p.Plain), ".") + ". " +
		"To try once more, choose Check for mail now in the tray menu. Restarting Libre Mail Tray starts another day of tries."
}

func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i >= 0 {
		return s[:i+1]
	}
	return s
}

// testWording rewords a problem for the Test connection button, where the
// person is already in Settings and nothing retries by itself.
func testWording(p *Problem, a *Account) string {
	server := fmt.Sprintf("“%s”", a.Host)
	switch p.Kind {
	case "login":
		return "The mail server rejected the user name or password. Check them and try again."
	case "login-other":
		return "The mail server did not accept the login. Its answer is shown below; check the user name and password and try again."
	case "unavailable":
		return "The mail server cannot log this account in right now. This is a problem on the mail server's side; try again in a few minutes."
	case "password-missing":
		return "Enter the password for this mailbox first."
	case "keyring":
		return "The system's password store could not be opened, so the saved password could not be read. If your password store is locked, unlock it and try again."
	case "too-many-connections":
		return "The mail server refused the connection because too many programs are already connected to this mailbox. Close one of them, or ask your mail provider to raise the limit."
	case "unknown-server":
		return fmt.Sprintf("No mail server was found at the name %s. Check the server name, and check that this computer is connected to the internet.", server)
	case "offline", "dropped":
		return fmt.Sprintf("Libre Mail Tray could not reach the mail server %s. Check that this computer is connected to the internet, then try again.", server)
	case "connect":
		return fmt.Sprintf("Libre Mail Tray could not connect to %s. The details below may say why.", server)
	case "other":
		return "Something went wrong while talking to the mail server. The server's own words are shown below."
	}
	return p.Plain
}
