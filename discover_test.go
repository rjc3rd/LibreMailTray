package main

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Settings files as two real providers publish them (Dec 8, 2026), shortened. The
// hosted domain is replaced by example.net.
const libreHostXML = `<?xml version="1.0" encoding="UTF-8"?>
<clientConfig version="1.1"><emailProvider id="librehost.dev"><domain>example.net</domain><displayName>Libre Host Mail</displayName><incomingServer type="imap"><hostname>mail.librehost.dev</hostname><port>993</port><socketType>SSL</socketType><authentication>password-cleartext</authentication><username>%EMAILADDRESS%</username></incomingServer><outgoingServer type="smtp"><hostname>mail.librehost.dev</hostname><port>587</port><socketType>STARTTLS</socketType><username>%EMAILADDRESS%</username></outgoingServer></emailProvider></clientConfig>`

const riseupXML = `<?xml version="1.0"?>
<clientConfig version="1.1">
    <emailProvider id="riseup.net">
      <domain>riseup.net</domain>
      <incomingServer type="pop3">
        <hostname>mail.riseup.net</hostname><port>995</port><socketType>SSL</socketType>
        <username>%EMAILADDRESS%</username>
      </incomingServer>
      <incomingServer type="imap">
         <hostname>mail.riseup.net</hostname>
         <port>993</port>
         <socketType>SSL</socketType>
         <username>%EMAILADDRESS%</username>
      </incomingServer>
    </emailProvider>
</clientConfig>`

func TestParseClientConfig(t *testing.T) {
	f := parseClientConfig([]byte(libreHostXML), "me@example.net", "me", "example.net")
	if f == nil || f.Host != "mail.librehost.dev" || f.Port != 993 || f.Security != SecurityTLS || f.Username != "me@example.net" {
		t.Fatalf("LibreHost: %+v", f)
	}
	f = parseClientConfig([]byte(riseupXML), "me@riseup.net", "me", "riseup.net")
	if f == nil || f.Host != "mail.riseup.net" || f.Port != 993 || f.Security != SecurityTLS {
		t.Fatalf("Riseup (POP3 listed first): %+v", f)
	}

	// SSL/TLS wins over STARTTLS; unencrypted servers are never used.
	mixed := `<clientConfig><emailProvider>
<incomingServer type="imap"><hostname>plain.example.com</hostname><port>143</port><socketType>plain</socketType></incomingServer>
<incomingServer type="imap"><hostname>st.example.com</hostname><port>143</port><socketType>STARTTLS</socketType><username>%EMAILLOCALPART%</username></incomingServer>
<incomingServer type="imap"><hostname>imap.%EMAILDOMAIN%</hostname><port>993</port><socketType>SSL</socketType></incomingServer>
</emailProvider></clientConfig>`
	f = parseClientConfig([]byte(mixed), "me@example.com", "me", "example.com")
	if f == nil || f.Host != "imap.example.com" || f.Username != "me@example.com" {
		t.Fatalf("mixed: %+v", f)
	}
	onlyStartTLS := strings.Replace(mixed, `<incomingServer type="imap"><hostname>imap.%EMAILDOMAIN%</hostname><port>993</port><socketType>SSL</socketType></incomingServer>`, "", 1)
	f = parseClientConfig([]byte(onlyStartTLS), "me@example.com", "me", "example.com")
	if f == nil || f.Host != "st.example.com" || f.Security != SecuritySTARTTLS || f.Username != "me" {
		t.Fatalf("STARTTLS only: %+v", f)
	}
	onlyPlain := `<clientConfig><emailProvider><incomingServer type="imap"><hostname>plain.example.com</hostname><port>143</port><socketType>plain</socketType></incomingServer></emailProvider></clientConfig>`
	for name, data := range map[string]string{
		"plain only":     onlyPlain,
		"not XML":        "<html><body>Not found</body></html>",
		"empty":          "",
		"broken":         "<clientConfig><emailProvider><incomingServer",
		"bad host":       `<clientConfig><emailProvider><incomingServer type="imap"><hostname>https://evil/</hostname><port>993</port><socketType>SSL</socketType></incomingServer></emailProvider></clientConfig>`,
		"no IMAP (POP3)": `<clientConfig><emailProvider><incomingServer type="pop3"><hostname>pop.example.com</hostname><port>995</port><socketType>SSL</socketType></incomingServer></emailProvider></clientConfig>`,
	} {
		if f := parseClientConfig([]byte(data), "me@example.com", "me", "example.com"); f != nil {
			t.Errorf("%s: got %+v, want nothing", name, f)
		}
	}
	// A missing port falls back to the usual one.
	noPort := `<clientConfig><emailProvider><incomingServer type="imap"><hostname>imap.example.com</hostname><socketType>SSL</socketType></incomingServer></emailProvider></clientConfig>`
	if f := parseClientConfig([]byte(noPort), "me@example.com", "me", "example.com"); f == nil || f.Port != 993 {
		t.Errorf("no port: %+v", f)
	}
}

func TestSplitEmail(t *testing.T) {
	for _, bad := range []string{"", "me", "@example.com", "me@", "me@localhost", "me@.com", "me@a..com", "m e@example.com", "me@example.com/x"} {
		if _, _, err := splitEmail(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	l, d, err := splitEmail("  Me@Example.COM. ")
	if err != nil || l != "Me" || d != "example.com" {
		t.Errorf("got %q %q %v", l, d, err)
	}
}

func TestBaseDomain(t *testing.T) {
	for in, want := range map[string]string{
		"mx1.riseup.net":        "riseup.net",
		"mail.librehost.dev":    "librehost.dev",
		"librehost.dev":         "librehost.dev",
		"mx.mail.example.co.uk": "example.co.uk",
		"localhost":             "",
	} {
		if got := baseDomain(in); got != want {
			t.Errorf("%s: got %q, want %q", in, got, want)
		}
	}
}

// fakeNet serves settings files for chosen host names from one HTTPS test
// server, and answers MX, SRV and server checks from tables.
type fakeNet struct {
	files  map[string]string // "host/path" → body
	mx     map[string]string
	srv    map[string]*net.SRV // "service.domain"
	open   map[string]bool     // "host:security" answers as an IMAP server
	asked  []string
	probes atomic.Int32
}

func (n *fakeNet) discoverer(t *testing.T) *discoverer {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		key := r.Header.Get("X-Test-Host") + r.URL.Path
		n.asked = append(n.asked, key)
		if r.URL.Query().Get("emailaddress") == "" {
			t.Errorf("%s: no emailaddress parameter", key)
		}
		body, ok := n.files[key]
		if !ok {
			http.NotFound(rw, r)
			return
		}
		rw.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	cl := srv.Client()
	inner := cl.Transport
	cl.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		host := r.URL.Query().Get("_host")
		q := r.URL.Query()
		q.Del("_host")
		r.URL.RawQuery = q.Encode()
		r.Header.Set("X-Test-Host", host)
		return inner.RoundTrip(r)
	})
	return &discoverer{
		http: cl,
		urlFor: func(host, path string) string {
			// The test server stands in for every host; the real host travels along.
			return srv.URL + path + "?_host=" + url.QueryEscape(host)
		},
		lookupMX: func(ctx context.Context, d string) ([]*net.MX, error) {
			if h, ok := n.mx[d]; ok {
				return []*net.MX{{Host: h + ".", Pref: 10}}, nil
			}
			return nil, errors.New("no MX")
		},
		lookupSRV: func(ctx context.Context, service, proto, d string) (string, []*net.SRV, error) {
			if r, ok := n.srv[service+"."+d]; ok {
				return "", []*net.SRV{r}, nil
			}
			return "", nil, errors.New("no SRV")
		},
		probe: func(a *Account) error {
			n.probes.Add(1)
			if n.open[a.Host+":"+a.Security] {
				return nil
			}
			return errors.New("nothing there")
		},
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDiscoverOrder(t *testing.T) {
	ctx := context.Background()

	// 1. The provider's own autoconfig host.
	n := &fakeNet{files: map[string]string{"autoconfig.riseup.net/mail/config-v1.1.xml": riseupXML}}
	f, err := n.discoverer(t).discover(ctx, "me@riseup.net")
	if err != nil || f == nil || f.Host != "mail.riseup.net" || f.Source != sourceAutoconfig || f.Where != "autoconfig.riseup.net" {
		t.Fatalf("autoconfig: %+v %v", f, err)
	}

	// 2. The .well-known file on the domain itself.
	n = &fakeNet{files: map[string]string{"example.org/.well-known/autoconfig/mail/config-v1.1.xml": libreHostXML}}
	f, _ = n.discoverer(t).discover(ctx, "me@example.org")
	if f == nil || f.Source != sourceWellKnown || f.Username != "me@example.org" {
		t.Fatalf("well-known: %+v (asked %v)", f, n.asked)
	}

	// 3. A domain hosted at LibreHost: found through its MX server's settings file.
	n = &fakeNet{
		files: map[string]string{"autoconfig.librehost.dev/mail/config-v1.1.xml": libreHostXML},
		mx:    map[string]string{"example.net": "mail.librehost.dev"},
	}
	f, _ = n.discoverer(t).discover(ctx, "me@example.net")
	if f == nil || f.Source != sourceMX || f.Host != "mail.librehost.dev" || f.Username != "me@example.net" || f.Where != "autoconfig.librehost.dev" {
		t.Fatalf("MX: %+v (asked %v)", f, n.asked)
	}

	// 4. DNS service records.
	n = &fakeNet{srv: map[string]*net.SRV{"imaps.example.net": {Target: "imap.provider.net.", Port: 993}}}
	f, _ = n.discoverer(t).discover(ctx, "me@example.net")
	if f == nil || f.Source != sourceSRV || f.Host != "imap.provider.net" || f.Security != SecurityTLS {
		t.Fatalf("SRV: %+v", f)
	}
	// "." means the domain has no such service.
	n = &fakeNet{srv: map[string]*net.SRV{"imaps.example.net": {Target: ".", Port: 0}}}
	if f, _ = n.discoverer(t).discover(ctx, "me@example.net"); f != nil {
		t.Fatalf("SRV '.': %+v", f)
	}

	// 5. Guesses: SSL/TLS on any name beats STARTTLS; imap. before mail.
	n = &fakeNet{open: map[string]bool{"mail.example.com:tls": true, "imap.example.com:starttls": true}}
	f, _ = n.discoverer(t).discover(ctx, "me@example.com")
	if f == nil || f.Source != sourceGuess || f.Host != "mail.example.com" || f.Port != 993 {
		t.Fatalf("guess: %+v", f)
	}
	n = &fakeNet{open: map[string]bool{"imap.example.com:starttls": true}}
	f, _ = n.discoverer(t).discover(ctx, "me@example.com")
	if f == nil || f.Host != "imap.example.com" || f.Security != SecuritySTARTTLS || f.Port != 143 {
		t.Fatalf("guess STARTTLS: %+v", f)
	}

	// Nothing anywhere.
	n = &fakeNet{}
	if f, err = n.discoverer(t).discover(ctx, "me@nothing.example"); f != nil || err != nil {
		t.Fatalf("nothing: %+v %v", f, err)
	}
	if n.probes.Load() != 6 {
		t.Errorf("guesses checked: %d, want 6", n.probes.Load())
	}

	// A bad address is refused before anything is looked up.
	n = &fakeNet{}
	if _, err = n.discoverer(t).discover(ctx, "not-an-address"); err == nil || len(n.asked) != 0 {
		t.Fatalf("bad address: %v, asked %v", err, n.asked)
	}
}

func TestDiscoverSlowGuessesGiveUp(t *testing.T) {
	old := probeTimeout
	probeTimeout = 200 * time.Millisecond
	defer func() { probeTimeout = old }()
	n := &fakeNet{}
	d := n.discoverer(t)
	d.probe = func(a *Account) error { time.Sleep(2 * time.Second); return nil }
	start := time.Now()
	f, _ := d.discover(context.Background(), "me@slow.example")
	if f != nil || time.Since(start) > time.Second {
		t.Fatalf("got %+v after %v", f, time.Since(start))
	}
}

func TestDiscoverRefusesPlainHTTPRedirect(t *testing.T) {
	plain := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Write([]byte(libreHostXML))
	}))
	defer plain.Close()
	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		http.Redirect(rw, r, plain.URL+"/mail/config-v1.1.xml", http.StatusFound)
	}))
	defer tlsSrv.Close()
	d := newDiscoverer()
	d.http.Transport = tlsSrv.Client().Transport
	d.urlFor = func(host, path string) string { return tlsSrv.URL + path }
	d.lookupMX = func(context.Context, string) ([]*net.MX, error) { return nil, errors.New("none") }
	d.lookupSRV = func(context.Context, string, string, string) (string, []*net.SRV, error) {
		return "", nil, errors.New("none")
	}
	d.probe = func(*Account) error { return errors.New("none") }
	if f, _ := d.discover(context.Background(), "me@example.com"); f != nil {
		t.Fatalf("followed a redirect to plain HTTP: %+v", f)
	}
}

func TestDiscoverRealServerCheck(t *testing.T) {
	// The real check connects without logging in.
	ts := startServer(t)
	host, port, _ := net.SplitHostPort(ts.addr)
	old := testTLSConfig
	testTLSConfig = &tls.Config{InsecureSkipVerify: true}
	defer func() { testTLSConfig = old }()
	d := newDiscoverer()
	a := Account{Host: host, Security: SecurityTLS, Username: "x"}
	a.normalize()
	a.Port, _ = strconv.Atoi(port)
	if err := d.probe(&a); err != nil {
		t.Fatalf("probe: %v", err)
	}
	a.Port = 1
	if err := d.probe(&a); err == nil {
		t.Fatal("probe of a closed port succeeded")
	}
}
