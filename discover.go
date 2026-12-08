package main

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

// Finding an account's IMAP settings from the email address alone, the way
// Thunderbird does when it adds an account. In this order:
//
//  1. The provider's own settings file at autoconfig.<domain>.
//  2. The same file under https://<domain>/.well-known/.
//  3. The settings file of the server that receives the domain's mail (MX),
//     for domains hosted by a provider (a LibreHost domain points to
//     mail.librehost.dev, whose settings are at autoconfig.librehost.dev).
//  4. DNS service records (_imaps._tcp and _imap._tcp, RFC 6186).
//  5. Common names (imap.<domain>, mail.<domain>, <domain>), kept only if an
//     IMAP server answers there with a valid certificate.
//
// Only HTTPS is used: a settings file fetched over plain HTTP could be changed
// by anyone on the network. The password is never sent to any of these; it is
// used only to log in to the IMAP server that was found. Mozilla's online
// provider list is left out on purpose, because it would tell Mozilla which
// domain is being looked up.

const (
	sourceAutoconfig = "autoconfig"
	sourceWellKnown  = "well-known"
	sourceMX         = "mx"
	sourceSRV        = "srv"
	sourceGuess      = "guess"
)

// Found is a discovered set of IMAP settings.
type Found struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
	Username string `json:"username"`
	Source   string `json:"source"` // one of the source constants
	Where    string `json:"where"`  // the address the settings came from, for the person to see
}

type discoverer struct {
	http      *http.Client
	lookupMX  func(ctx context.Context, domain string) ([]*net.MX, error)
	lookupSRV func(ctx context.Context, service, proto, domain string) (string, []*net.SRV, error)
	probe     func(a *Account) error
	urlFor    func(host, path string) string // https://host/path; tests point it elsewhere
}

const discoverFileLimit = 256 << 10

// How long a guessed server name gets to answer (shorter in tests).
var probeTimeout = 8 * time.Second

func newDiscoverer() *discoverer {
	var r net.Resolver
	return &discoverer{
		http: &http.Client{
			Timeout: 10 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("too many redirects")
				}
				if req.URL.Scheme != "https" {
					return errors.New("redirect away from HTTPS")
				}
				return nil
			},
		},
		lookupMX:  r.LookupMX,
		lookupSRV: r.LookupSRV,
		probe: func(a *Account) error {
			c, err := connect(a)
			if err != nil {
				return err
			}
			c.Terminate()
			return nil
		},
		urlFor: func(host, path string) string { return "https://" + host + path },
	}
}

// splitEmail returns the part before and after the @ of a plausible address.
func splitEmail(email string) (local, domain string, err error) {
	email = strings.TrimSpace(email)
	at := strings.LastIndex(email, "@")
	if at < 1 || at == len(email)-1 || strings.ContainsAny(email, " \t\r\n/\\") {
		return "", "", errors.New("Enter your full email address, for example name@example.com.")
	}
	local, domain = email[:at], strings.ToLower(strings.TrimSuffix(email[at+1:], "."))
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.Contains(domain, "..") {
		return "", "", errors.New("The part after the @ does not look like a domain name. Enter your full email address, for example name@example.com.")
	}
	return local, domain, nil
}

// discover tries each source in turn and returns the first usable settings,
// or nil when none was found.
func (d *discoverer) discover(ctx context.Context, email string) (*Found, error) {
	local, domain, err := splitEmail(email)
	if err != nil {
		return nil, err
	}
	email = local + "@" + domain

	try := func(host, path, source string) *Found {
		if ctx.Err() != nil {
			return nil
		}
		f := d.fetchConfig(ctx, d.urlFor(host, path), email, local, domain)
		if f != nil {
			f.Source, f.Where = source, host
		}
		return f
	}
	if f := try("autoconfig."+domain, "/mail/config-v1.1.xml", sourceAutoconfig); f != nil {
		return f, nil
	}
	if f := try(domain, "/.well-known/autoconfig/mail/config-v1.1.xml", sourceWellKnown); f != nil {
		return f, nil
	}
	if mxDomain := d.mxDomain(ctx, domain); mxDomain != "" && mxDomain != domain {
		if f := try("autoconfig."+mxDomain, "/mail/config-v1.1.xml", sourceMX); f != nil {
			return f, nil
		}
	}
	if f := d.fromSRV(ctx, domain, email); f != nil {
		return f, nil
	}
	return d.guess(ctx, domain, email), nil
}

// The parts of a Thunderbird settings file that matter here.
type clientConfig struct {
	Providers []struct {
		Incoming []struct {
			Type       string `xml:"type,attr"`
			Hostname   string `xml:"hostname"`
			Port       int    `xml:"port"`
			SocketType string `xml:"socketType"`
			Username   string `xml:"username"`
		} `xml:"incomingServer"`
	} `xml:"emailProvider"`
}

func (d *discoverer) fetchConfig(ctx context.Context, u, email, local, domain string) *Found {
	pu, err := url.Parse(u)
	if err != nil {
		return nil
	}
	q := pu.Query()
	q.Set("emailaddress", email) // as Thunderbird sends it; some providers use it
	pu.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pu.String(), nil)
	if err != nil {
		return nil
	}
	req.Header.Set("User-Agent", "Libre Mail Tray/"+version)
	res, err := d.http.Do(req)
	if err != nil {
		return nil
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, discoverFileLimit+1))
	if err != nil || len(data) > discoverFileLimit {
		return nil
	}
	return parseClientConfig(data, email, local, domain)
}

// parseClientConfig picks the first IMAP server with encryption: SSL/TLS
// first, then STARTTLS. Servers without encryption are never used.
func parseClientConfig(data []byte, email, local, domain string) *Found {
	var cc clientConfig
	if err := xml.Unmarshal(data, &cc); err != nil {
		return nil
	}
	var starttls *Found
	for _, p := range cc.Providers {
		for _, in := range p.Incoming {
			if !strings.EqualFold(in.Type, "imap") {
				continue
			}
			f := &Found{Host: strings.TrimSuffix(strings.TrimSpace(in.Hostname), "."), Port: in.Port}
			f.Host = fillPlaceholders(f.Host, email, local, domain)
			f.Username = fillPlaceholders(strings.TrimSpace(in.Username), email, local, domain)
			if f.Username == "" {
				f.Username = email
			}
			switch strings.ToUpper(strings.TrimSpace(in.SocketType)) {
			case "SSL", "TLS":
				f.Security = SecurityTLS
			case "STARTTLS":
				f.Security = SecuritySTARTTLS
			default:
				continue
			}
			a := Account{Host: f.Host, Port: f.Port, Security: f.Security, Username: f.Username}
			a.normalize()
			if a.validate() != nil {
				continue
			}
			f.Port = a.Port
			if f.Security == SecurityTLS {
				return f
			}
			if starttls == nil {
				starttls = f
			}
		}
	}
	return starttls
}

func fillPlaceholders(s, email, local, domain string) string {
	return strings.NewReplacer("%EMAILADDRESS%", email, "%EMAILLOCALPART%", local, "%EMAILDOMAIN%", domain).Replace(s)
}

// mxDomain is the domain of the server that receives the domain's mail:
// mx1.riseup.net gives riseup.net, mail.librehost.dev gives librehost.dev.
func (d *discoverer) mxDomain(ctx context.Context, domain string) string {
	mxs, err := d.lookupMX(ctx, domain)
	if err != nil || len(mxs) == 0 {
		return ""
	}
	sort.SliceStable(mxs, func(i, j int) bool { return mxs[i].Pref < mxs[j].Pref })
	host := strings.ToLower(strings.TrimSuffix(mxs[0].Host, "."))
	return baseDomain(host)
}

// baseDomain keeps the last two labels of a name, or three for country
// domains with a short second level such as example.co.uk.
func baseDomain(host string) string {
	labels := strings.Split(host, ".")
	n := len(labels)
	if n < 2 {
		return ""
	}
	if n >= 3 && len(labels[n-1]) == 2 && len(labels[n-2]) <= 3 {
		return strings.Join(labels[n-3:], ".")
	}
	return strings.Join(labels[n-2:], ".")
}

func (d *discoverer) fromSRV(ctx context.Context, domain, email string) *Found {
	for _, s := range []struct {
		service  string
		security string
	}{{"imaps", SecurityTLS}, {"imap", SecuritySTARTTLS}} {
		if ctx.Err() != nil {
			return nil
		}
		_, recs, err := d.lookupSRV(ctx, s.service, "tcp", domain)
		if err != nil || len(recs) == 0 {
			continue
		}
		// Records are sorted by priority already; "." means "no such service".
		r := recs[0]
		host := strings.TrimSuffix(r.Target, ".")
		if host == "" || r.Port == 0 {
			continue
		}
		return &Found{Host: host, Port: int(r.Port), Security: s.security, Username: email, Source: sourceSRV, Where: "_" + s.service + "._tcp." + domain}
	}
	return nil
}

// guess checks common server names. A name counts only if an IMAP server
// answers there over an encrypted connection with a valid certificate; no
// login is tried, so a wrong guess never counts as a failed login. All names
// are checked at once, each for at most probeTimeout, and the first in the
// order below that answered wins.
func (d *discoverer) guess(ctx context.Context, domain, email string) *Found {
	var tries []Account
	for _, sec := range []string{SecurityTLS, SecuritySTARTTLS} {
		for _, h := range []string{"imap." + domain, "mail." + domain, domain} {
			a := Account{Host: h, Security: sec, Username: email}
			a.normalize()
			tries = append(tries, a)
		}
	}
	ok := make([]chan bool, len(tries))
	for i := range tries {
		ok[i] = make(chan bool, 1)
		go func(a Account, out chan bool) { out <- d.probe(&a) == nil }(tries[i], ok[i])
	}
	deadline := time.NewTimer(probeTimeout)
	defer deadline.Stop()
	for i, a := range tries {
		select {
		case good := <-ok[i]:
			if good {
				return &Found{Host: a.Host, Port: a.Port, Security: a.Security, Username: email, Source: sourceGuess, Where: a.Host}
			}
		case <-deadline.C:
			return nil
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// foundWording says in a sentence where the settings came from.
func foundWording(f *Found) string {
	switch f.Source {
	case sourceAutoconfig, sourceWellKnown:
		return fmt.Sprintf("Libre Mail Tray found these settings in your mail provider's setup file at %s.", f.Where)
	case sourceMX:
		return fmt.Sprintf("Libre Mail Tray found these settings in the setup file of the server that receives your mail, at %s.", f.Where)
	case sourceSRV:
		return "Libre Mail Tray found these settings in your domain's DNS records."
	default:
		return fmt.Sprintf("Libre Mail Tray guessed these settings, because a mail server answered at %s. If the login does not work, choose Change settings and check them against your provider's help pages.", f.Where)
	}
}

func (app *App) discover(ctx context.Context, email string) (*Found, error) {
	d := app.finder
	if f := os.Getenv("LIBRE_MAIL_TRAY_DEV_AUTOCONFIG"); f != "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(email)), "@practice.test") {
		// Development: a settings file on disk stands in for practice.test's
		// own, so the whole setup can be tried against the practice server.
		local, domain, err := splitEmail(email)
		if err != nil {
			return nil, err
		}
		data, err := os.ReadFile(f)
		if err != nil {
			return nil, err
		}
		found := parseClientConfig(data, local+"@"+domain, local, domain)
		if found != nil {
			found.Source, found.Where = sourceAutoconfig, "autoconfig.practice.test"
		}
		return found, nil
	}
	if d == nil {
		d = newDiscoverer()
	}
	return d.discover(ctx, email)
}
