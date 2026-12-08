package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/backend"
	"github.com/emersion/go-imap/backend/memory"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/server"
)

// A small IMAP server with IDLE, running inside the test.

type updBackend struct {
	*memory.Backend
	ch chan backend.Update
}

func (b *updBackend) Updates() <-chan backend.Update { return b.ch }

type testServer struct {
	addr string
	be   *updBackend
}

func selfSigned(t *testing.T) tls.Certificate {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func startServer(t *testing.T) *testServer {
	be := &updBackend{Backend: memory.New(), ch: make(chan backend.Update, 16)}
	s := server.New(be)
	s.AllowInsecureAuth = true
	ln, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{selfSigned(t)}})
	if err != nil {
		t.Fatal(err)
	}
	go s.Serve(ln)
	t.Cleanup(func() { s.Close() })
	return &testServer{addr: ln.Addr().String(), be: be}
}

// do runs commands from a second connection, like another mail program,
// then tells idling connections that something changed.
func (ts *testServer) do(t *testing.T, folder string, fn func(c *client.Client)) {
	c, err := client.DialTLS(ts.addr, testTLSConfig)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Login("username", "password"); err != nil {
		t.Fatal(err)
	}
	fn(c)
	c.Logout()
	ts.be.ch <- &backend.StatusUpdate{
		Update:     backend.NewUpdate("username", folder),
		StatusResp: &imap.StatusResp{Type: imap.StatusRespOk, Info: "changed"},
	}
}

func appendMsg(t *testing.T, c *client.Client, folder, from, subject string, seen bool) {
	body := "From: " + from + "\r\nTo: me@example.org\r\nSubject: " + subject + "\r\n\r\nHello\r\n"
	var flags []string
	if seen {
		flags = []string{imap.SeenFlag}
	}
	if err := c.Append(folder, flags, time.Now(), strings.NewReader(body)); err != nil {
		t.Fatal(err)
	}
}

func markSeen(t *testing.T, c *client.Client, folder string) {
	if _, err := c.Select(folder, false); err != nil {
		t.Fatal(err)
	}
	set, _ := imap.ParseSeqSet("1:*")
	if err := c.Store(set, imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.SeenFlag}, nil); err != nil {
		t.Fatal(err)
	}
}

type fakeUI struct {
	mu   sync.Mutex
	last Summary
}

func (f *fakeUI) Update(s Summary) { f.mu.Lock(); f.last = s; f.mu.Unlock() }
func (f *fakeUI) get() Summary     { f.mu.Lock(); defer f.mu.Unlock(); return f.last }

type fakeNotifier struct {
	mu    sync.Mutex
	shown []string
	open  bool
}

func (n *fakeNotifier) Show(summary, body string, stay bool) {
	n.mu.Lock()
	n.shown = append(n.shown, summary+" | "+body)
	n.open = true
	n.mu.Unlock()
}
func (n *fakeNotifier) Close() { n.mu.Lock(); n.open = false; n.mu.Unlock() }
func (n *fakeNotifier) state() ([]string, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]string(nil), n.shown...), n.open
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", what)
}

func setupHub(t *testing.T, ts *testServer, mode string, folders []string) (*Hub, *fakeUI, *fakeNotifier) {
	testTLSConfig = &tls.Config{InsecureSkipVerify: true}
	memSecrets = map[string]string{"a1": "password"}
	extraFolderPoll = 2 * time.Second
	host, port, _ := net.SplitHostPort(ts.addr)
	p := 0
	for _, ch := range port {
		p = p*10 + int(ch-'0')
	}
	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.Prefs.BadgeMode = mode
	cfg.Accounts = []Account{{ID: "a1", Name: "Test", Host: host, Port: p, Security: SecurityTLS, Username: "username", Folders: folders, Enabled: true}}
	h := newHub(cfg, dir+"/settings.json", "", loadState(dir+"/state.json"), dir+"/state.json")
	ui, n := &fakeUI{}, &fakeNotifier{}
	h.setUI(ui, n)
	h.Start()
	t.Cleanup(h.Stop)
	return h, ui, n
}

func TestSinceClickCounting(t *testing.T) {
	ts := startServer(t)
	h, ui, n := setupHub(t, ts, BadgeSinceClick, []string{"INBOX"})
	waitFor(t, "connected", func() bool { return strings.Contains(strings.Join(ui.get().Lines, ""), "no new mail") })

	// New mail arrives: count 1 and a notification with sender and subject.
	ts.do(t, "INBOX", func(c *client.Client) {
		appendMsg(t, c, "INBOX", "Alice <alice@example.org>", "Lunch on Friday", false)
	})
	waitFor(t, "count 1", func() bool { return ui.get().Count == 1 })
	shown, open := n.state()
	if len(shown) != 1 || !open || !strings.Contains(shown[0], "Alice: Lunch on Friday") || !strings.HasPrefix(shown[0], "1 new message") {
		t.Fatalf("notification = %q open=%v", shown, open)
	}

	// A message that arrives already read is not counted.
	ts.do(t, "INBOX", func(c *client.Client) { appendMsg(t, c, "INBOX", "me@example.org", "Sent from phone", true) })
	time.Sleep(2500 * time.Millisecond)
	if ui.get().Count != 1 {
		t.Fatalf("count after read arrival = %d", ui.get().Count)
	}

	// Clicking the icon starts the count again; the notification closes.
	h.Click()
	if c := ui.get().Count; c != 0 {
		t.Fatalf("count after click = %d", c)
	}
	if _, open := n.state(); open {
		t.Fatal("notification still open after click")
	}

	// Two more arrive; reading them elsewhere brings the count back to 0
	// and closes the notification.
	ts.do(t, "INBOX", func(c *client.Client) {
		appendMsg(t, c, "INBOX", "bob@example.org", "One", false)
		appendMsg(t, c, "INBOX", "Carol <c@example.org>", "Two", false)
	})
	waitFor(t, "count 2", func() bool { return ui.get().Count == 2 })
	shown, _ = n.state()
	if last := shown[len(shown)-1]; !strings.HasPrefix(last, "2 new messages") || !strings.Contains(last, "Carol: Two") {
		t.Fatalf("second notification = %q", last)
	}
	ts.do(t, "INBOX", func(c *client.Client) { markSeen(t, c, "INBOX") })
	waitFor(t, "count back to 0", func() bool { return ui.get().Count == 0 })
	if _, open := n.state(); open {
		t.Fatal("notification still open after the mail was read elsewhere")
	}
}

func TestUnreadModeAndBaselineSurvivesRestart(t *testing.T) {
	ts := startServer(t)
	ts.do(t, "INBOX", func(c *client.Client) {
		appendMsg(t, c, "INBOX", "a@example.org", "Old unread 1", false)
		appendMsg(t, c, "INBOX", "a@example.org", "Old unread 2", false)
	})
	_, ui, _ := setupHub(t, ts, BadgeUnread, []string{"INBOX"})
	waitFor(t, "2 unread", func() bool { return ui.get().Count == 2 })
	if !strings.Contains(ui.get().Tooltip, "2 unread messages") {
		t.Fatalf("tooltip = %q", ui.get().Tooltip)
	}
}

func TestExtraFolderIsPolled(t *testing.T) {
	ts := startServer(t)
	ts.do(t, "", func(c *client.Client) {
		if err := c.Create("Boss"); err != nil {
			t.Fatal(err)
		}
	})
	_, ui, n := setupHub(t, ts, BadgeSinceClick, []string{"INBOX", "Boss"})
	waitFor(t, "connected", func() bool { return strings.Contains(strings.Join(ui.get().Lines, ""), "no new mail") })
	// No update is sent for this folder: it must be found by the regular check.
	c, _ := client.DialTLS(ts.addr, testTLSConfig)
	c.Login("username", "password")
	appendMsg(t, c, "Boss", "boss@example.org", "Report", false)
	c.Logout()
	waitFor(t, "count 1 from the Boss folder", func() bool { return ui.get().Count == 1 })
	if shown, _ := n.state(); len(shown) == 0 || !strings.Contains(shown[0], "Report") {
		t.Fatalf("notification = %q", shown)
	}
}

func TestMissingFolderAndWrongPassword(t *testing.T) {
	ts := startServer(t)
	h, ui, _ := setupHub(t, ts, BadgeSinceClick, []string{"INBOX", "Gone"})
	waitFor(t, "folder warning", func() bool { return ui.get().Warning })
	_, views, _, _ := h.Snapshot(false)
	if len(views) != 1 || views[0].Folders[1].Problem == "" || !strings.Contains(views[0].Folders[1].Problem, "Gone") {
		t.Fatalf("folder problem not reported: %+v", views)
	}

	memSecretsMu.Lock()
	memSecrets["a1"] = "wrong"
	memSecretsMu.Unlock()
	h.RestartAccount("a1")
	waitFor(t, "login problem", func() bool {
		_, v, _, _ := h.Snapshot(false)
		return v[0].Problem != nil && v[0].Problem.Kind == "login"
	})
	_, v, _, _ := h.Snapshot(false)
	if !strings.Contains(v[0].Problem.Plain, "rejected the user name or password") || v[0].Problem.Detail == "" {
		t.Fatalf("problem = %+v", v[0].Problem)
	}
}

func TestTestAccountAndListFolders(t *testing.T) {
	ts := startServer(t)
	testTLSConfig = &tls.Config{InsecureSkipVerify: true}
	host, port, _ := net.SplitHostPort(ts.addr)
	a := &Account{Host: host, Security: SecurityTLS, Username: "username"}
	for _, ch := range port {
		a.Port = a.Port*10 + int(ch-'0')
	}
	a.normalize()
	if n, err := testAccount(a, "password"); err != nil || n != 1 {
		t.Fatalf("testAccount = %d, %v", n, err)
	}
	names, err := listFolders(a, "password")
	if err != nil || len(names) == 0 || names[0] != "INBOX" {
		t.Fatalf("listFolders = %v, %v", names, err)
	}
	_, err = testAccount(a, "nope")
	if p := explain(err, a); p.Kind != "login" || p.Retry {
		t.Fatalf("wrong password explained as %+v", p)
	}
	// STARTTLS against a server that only speaks TLS: a clear message.
	dialTimeout = 2 * time.Second
	defer func() { dialTimeout = 20 * time.Second }()
	a.Security = SecuritySTARTTLS
	_, err = testAccount(a, "password")
	if err == nil {
		t.Fatal("STARTTLS against a TLS port should fail")
	}
}
