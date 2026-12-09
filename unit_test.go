package main

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestSplitExec(t *testing.T) {
	cases := map[string][]string{
		"/usr/bin/thunderbird %u":                                                {"/usr/bin/thunderbird"},
		`"/opt/My Mail/mail" --flag %U`:                                          {"/opt/My Mail/mail", "--flag"},
		"env GTK_THEME=Adwaita evolution %u":                                     {"env", "GTK_THEME=Adwaita", "evolution"},
		"/usr/bin/flatpak run --branch=stable org.mozilla.Thunderbird @@u %u @@": {"/usr/bin/flatpak", "run", "--branch=stable", "org.mozilla.Thunderbird", "@@u", "@@"},
		`prog "a \"quoted\" arg" 100%%`:                                          {"prog", `a "quoted" arg`, "100%"},
	}
	for in, want := range cases {
		if got := splitExec(in); !reflect.DeepEqual(got, want) {
			t.Errorf("splitExec(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMailAppFromEntry(t *testing.T) {
	m, err := mailAppFromEntry("thunderbird.desktop", map[string]string{
		"Name": "Thunderbird", "Exec": "/usr/bin/thunderbird %u", "StartupWMClass": "thunderbird-default"})
	if err != nil || m.Name != "Thunderbird" || !reflect.DeepEqual(m.ProcNames, []string{"thunderbird"}) || m.Argv[0] != "/usr/bin/thunderbird" {
		t.Fatalf("thunderbird: %+v %v", m, err)
	}
	m, _ = mailAppFromEntry("org.mozilla.Thunderbird.desktop", map[string]string{
		"Name": "Thunderbird", "Exec": "/usr/bin/flatpak run --branch=stable --arch=x86_64 --command=thunderbird org.mozilla.Thunderbird %u"})
	if !contains(m.ProcNames, "thunderbird") || contains(m.ProcNames, "flatpak") {
		t.Fatalf("flatpak names: %q", m.ProcNames)
	}
	m, _ = mailAppFromEntry("evo.desktop", map[string]string{"Name": "Evolution", "Exec": "env GDK_BACKEND=x11 evolution %U"})
	if !contains(m.ProcNames, "evolution") || contains(m.ProcNames, "env") {
		t.Fatalf("env names: %q", m.ProcNames)
	}
	if _, err := mailAppFromEntry("x.desktop", map[string]string{"Name": "X"}); err == nil {
		t.Fatal("an entry without Exec should be refused")
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func TestDesktopEntryOnlyMainGroup(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.desktop")
	os.WriteFile(p, []byte("[Desktop Entry]\nName=Mail\nExec=mail %u\n[Desktop Action Compose]\nExec=mail -compose\nName=Write\n"), 0o644)
	e, err := desktopEntry(p)
	if err != nil || e["Exec"] != "mail %u" || e["Name"] != "Mail" {
		t.Fatalf("%v %v", e, err)
	}
}

func TestExplain(t *testing.T) {
	a := &Account{Host: "imap.example.com", Port: 993}
	check := func(err error, kind string, retry bool) {
		t.Helper()
		p := explain(err, a)
		if p.Kind != kind || p.Retry != retry || p.Plain == "" || !strings.HasSuffix(p.Plain, ".") {
			t.Errorf("explain(%v) = %+v, want kind %s retry %v", err, p, kind, retry)
		}
	}
	check(errNoPassword, "password-missing", false)
	check(&keyringError{errors.New("locked")}, "keyring", true)
	check(atStage(stageConnect, errors.New("Maximum number of connections from user+IP exceeded (mail_max_userip_connections=10)")), "too-many-connections", true)
	check(atStage(stageLogin, errors.New("[ALERT] Too many simultaneous connections. (Failure)")), "too-many-connections", true)
	check(atStage(stageLogin, errors.New("[AUTHENTICATIONFAILED] Authentication failed.")), "login", false)
	check(atStage(stageLogin, errors.New("Something odd")), "login-other", true)
	// Riseup's answer on Dec 9, 2026 during a short outage: not a wrong password.
	check(atStage(stageLogin, errors.New("Account is temporarily unavailable.")), "unavailable", true)
	check(atStage(stageLogin, errors.New("[UNAVAILABLE] Internal error occurred. Refer to server log for more information.")), "unavailable", true)
	if !explain(atStage(stageLogin, errors.New("Account is temporarily unavailable.")), a).Quiet {
		t.Error("a short server outage should not show a warning at once")
	}
	if p := explain(atStage(stageLogin, errors.New("Something odd")), a); p.RetryAfter < 30*time.Minute {
		t.Errorf("an unexplained login refusal should be retried rarely, got %v", p.RetryAfter)
	}
	check(atStage(stageConnect, &net.DNSError{Err: "no such host", Name: "x", IsNotFound: true}), "unknown-server", true)
	check(atStage(stageConnect, &net.DNSError{Err: "server misbehaving", Name: "x", IsTemporary: true}), "offline", true)
	check(atStage(stageConnect, &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), "refused", true)
	check(atStage(stageConnect, &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}}), "certificate", true)
	check(atStage(stageConnect, x509.HostnameError{Certificate: &x509.Certificate{}, Host: "x"}), "certificate", true)
	check(atStage(stageConnect, tls.RecordHeaderError{Msg: "first record does not look like a TLS handshake"}), "not-tls", false)
	check(atStage(stageConnect, errNoSTARTTLS), "no-starttls", false)
	check(atStage(stageSession, io.EOF), "dropped", true)
	check(atStage(stageConnect, &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ENETUNREACH)}), "offline", true)
	if !explain(atStage(stageSession, io.EOF), a).Quiet {
		t.Error("a dropped connection should be quiet at first")
	}
}

// The owner's schedule (Dec 9, 2026): one quick try, then 2 minutes,
// 5 minutes, half an hour, and once an hour from then on.
func TestRetryDelayGrows(t *testing.T) {
	p := &Problem{Retry: true}
	want := []time.Duration{5 * time.Second, 2 * time.Minute, 5 * time.Minute, 30 * time.Minute, time.Hour, time.Hour}
	for i, w := range want {
		if d := retryDelay(p, i); d != w {
			t.Errorf("try %d: wait %v, want %v", i, d, w)
		}
	}
	if retryDelay(p, 999) != time.Hour {
		t.Error("the wait should stay at one hour")
	}
	// A problem with a longer wait of its own never waits less than that.
	slow := &Problem{Retry: true, RetryAfter: 30 * time.Minute}
	if retryDelay(slow, 0) != 30*time.Minute || retryDelay(slow, 9) != time.Hour {
		t.Error("RetryAfter should be the shortest wait")
	}
	// One day of tries at this pace is about 24 logins.
	var total time.Duration
	n := 0
	for total < giveUpAfter {
		total += retryDelay(p, n)
		n++
	}
	if n < 20 || n > 30 {
		t.Errorf("%d tries in a day", n)
	}
}

func TestStoppedProblem(t *testing.T) {
	a := &Account{Host: "imap.example.com", Port: 993}
	p := explain(atStage(stageLogin, errors.New("Account is temporarily unavailable.")), a)
	q := stopped(p, true)
	if q.Retry || q.Quiet || !q.Stopped || !q.GaveUp || q.Kind != "unavailable" {
		t.Fatalf("stopped = %+v", q)
	}
	if !p.Retry || p.Stopped {
		t.Fatal("stopped must not change the original problem")
	}
	if !strings.Contains(q.Plain, "The last answer was: The mail server cannot log this account in right now. To try once more, choose Check for mail now") {
		t.Fatalf("wording: %q", q.Plain)
	}
}

func TestDamagedConfigIsKept(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	os.WriteFile(p, []byte("{not json"), 0o600)
	cfg, warn := loadConfig(p)
	if warn == "" || len(cfg.Accounts) != 0 {
		t.Fatal("damaged settings not reported")
	}
	matches, _ := filepath.Glob(p + ".damaged-*")
	if len(matches) != 1 {
		t.Fatal("damaged settings not kept aside")
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Fatal("damaged file should have been moved")
	}
}

func TestConfigRoundTripAndNormalize(t *testing.T) {
	p := filepath.Join(t.TempDir(), "settings.json")
	c := defaultConfig()
	c.Accounts = []Account{{ID: "x", Host: " imap.a.org ", Username: "me", Security: "starttls", Folders: []string{"INBOX", "INBOX", ""}}}
	c.normalize()
	if c.Accounts[0].Port != 143 || c.Accounts[0].Host != "imap.a.org" || len(c.Accounts[0].Folders) != 1 {
		t.Fatalf("normalize: %+v", c.Accounts[0])
	}
	if err := saveConfig(p, c); err != nil {
		t.Fatal(err)
	}
	back, warn := loadConfig(p)
	if warn != "" || !reflect.DeepEqual(back.Accounts, c.Accounts) {
		t.Fatalf("round trip: %+v %s", back, warn)
	}
	if info, _ := os.Stat(p); info.Mode().Perm() != 0o600 {
		t.Fatalf("settings file mode %v", info.Mode().Perm())
	}
}

func TestValidate(t *testing.T) {
	bad := []Account{
		{Host: "", Username: "u", Port: 993},
		{Host: "imaps://x.org", Username: "u", Port: 993},
		{Host: "me@x.org", Username: "u", Port: 993},
		{Host: "x.org", Username: "", Port: 993},
		{Host: "x.org", Username: "u", Port: 70000},
	}
	for _, a := range bad {
		if a.validate() == nil {
			t.Errorf("%+v should be refused", a)
		}
	}
	good := Account{Host: "imap.x.org", Username: "u", Port: 993}
	if err := good.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestCountNew(t *testing.T) {
	unseen := []uint32{3, 7, 9}
	if countNew(BadgeUnread, unseen, Baseline{}, false) != 3 {
		t.Fatal("unread")
	}
	if countNew(BadgeSinceClick, unseen, Baseline{UID: 8}, true) != 1 {
		t.Fatal("since click")
	}
	if countNew(BadgeSinceClick, unseen, Baseline{}, false) != 0 {
		t.Fatal("no baseline yet")
	}
}

func TestNotificationText(t *testing.T) {
	p := defaultConfig().Prefs
	pending := []Arrival{{AccountID: "a", From: "Ann", Subject: "Hi <b>there</b>"}, {AccountID: "b", From: "Bob", Subject: ""}}
	title, body := notificationText(2, p, pending, true, map[string]string{"a": "Work", "b": "Home"})
	if title != "2 new messages" || !strings.HasPrefix(body, "Bob: (no subject) (Home)") || !strings.Contains(body, "Hi &lt;b&gt;there&lt;/b&gt;") {
		t.Fatalf("%q / %q", title, body)
	}
	p.NotifyDetails = false
	_, body = notificationText(1, p, pending[:1], false, nil)
	if body != "Click to open your mail program." {
		t.Fatalf("no-details body %q", body)
	}
	p.BadgeMode = BadgeUnread
	if title, _ := notificationText(1, p, nil, false, nil); title != "1 unread message" {
		t.Fatal(title)
	}
}

func TestQuoteExecArg(t *testing.T) {
	if quoteExecArg("/home/u/.local/bin/libre-mail-tray") != "/home/u/.local/bin/libre-mail-tray" {
		t.Fatal("plain path changed")
	}
	if got := quoteExecArg(`/opt/My Apps/x`); got != `"/opt/My Apps/x"` {
		t.Fatal(got)
	}
	if got := splitExec(quoteExecArg(`/a b/"c"`) + " --background"); !reflect.DeepEqual(got, []string{`/a b/"c"`, "--background"}) {
		t.Fatalf("%q", got)
	}
}

// Runs only on request (LIBRE_MAIL_TRAY_KEYRING_TEST=1): saves, reads and
// deletes one throwaway entry in the real system password store.
func TestRealKeyring(t *testing.T) {
	if os.Getenv("LIBRE_MAIL_TRAY_KEYRING_TEST") != "1" {
		t.Skip("set LIBRE_MAIL_TRAY_KEYRING_TEST=1 to try the real password store")
	}
	memSecrets = nil
	id := "keyring-test-" + newID()
	if err := setPassword(id, "not-a-real-password"); err != nil {
		t.Fatal(err)
	}
	if p, err := getPassword(id); err != nil || p != "not-a-real-password" {
		t.Fatalf("read back %q, %v", p, err)
	}
	if err := deletePassword(id); err != nil {
		t.Fatal(err)
	}
	if _, err := getPassword(id); !errors.Is(err, errNoPassword) {
		t.Fatalf("after delete: %v", err)
	}
}

func TestClickWhenOpenChoices(t *testing.T) {
	for in, want := range map[string]string{
		ClickClose: ClickClose, ClickFront: ClickFront, ClickMinimize: ClickMinimize,
		"": ClickClose, "hide": ClickClose, "MINIMIZE": ClickClose,
	} {
		c := defaultConfig()
		c.Prefs.ClickWhenOpen = in
		c.normalize()
		if c.Prefs.ClickWhenOpen != want {
			t.Errorf("%q became %q, want %q", in, c.Prefs.ClickWhenOpen, want)
		}
	}
}

// Undo at the very moment the two minutes run out must keep the password.
func TestUndoBeatsRemovalTimer(t *testing.T) {
	memSecrets = map[string]string{}
	defer func() { memSecrets = nil }()
	dir := t.TempDir()
	cfg := defaultConfig()
	cfg.Accounts = []Account{{ID: "a1", Host: "imap.example.com", Username: "me", Enabled: false}}
	cfg.normalize()
	h := newHub(cfg, dir+"/settings.json", "", &State{Baselines: map[string]map[string]Baseline{}}, dir+"/state.json")
	_ = setPassword("a1", "secret")
	if err := h.RemoveAccount("a1"); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	r := h.removed
	h.mu.Unlock()
	if err := h.UndoRemove("a1"); err != nil {
		t.Fatal(err)
	}
	h.finishRemoval(r) // the timer firing just after Undo
	if _, err := getPassword("a1"); err != nil {
		t.Fatalf("password lost after Undo: %v", err)
	}
}

// An account cut off for a while no longer adds its old count to the badge
// (Dec 9, 2026: a red 1 stayed while the account could not log in).
func TestStaleCountNotShown(t *testing.T) {
	cfg := defaultConfig()
	cfg.Accounts = []Account{{ID: "a1", Host: "imap.example.com", Username: "me", Enabled: true, Folders: []string{"INBOX"}}}
	cfg.normalize()
	st := &State{Baselines: map[string]map[string]Baseline{"a1": {"INBOX": {UIDValidity: 7, UID: 10}}}}
	h := newHub(cfg, t.TempDir()+"/settings.json", "", st, t.TempDir()+"/state.json")
	h.accts["a1"] = &acctState{status: "ok", folders: map[string]*FolderInfo{"INBOX": {UIDValidity: 7, UIDNext: 12, Unseen: []uint32{11}}}}
	if s := h.summaryLocked(); s.Count != 1 {
		t.Fatalf("count while connected = %d, want 1", s.Count)
	}
	acc := h.accts["a1"]
	acc.problem = explain(atStage(stageLogin, errors.New("Account is temporarily unavailable.")), &cfg.Accounts[0])
	acc.problemSince = time.Now()
	if s := h.summaryLocked(); s.Count != 1 || s.Warning {
		t.Fatalf("a brief outage: count %d warning %v, want 1 and no warning", s.Count, s.Warning)
	}
	acc.problemSince = time.Now().Add(-3 * time.Minute)
	if s := h.summaryLocked(); s.Count != 0 || !s.Warning {
		t.Fatalf("a lasting outage: count %d warning %v, want 0 and a warning", s.Count, s.Warning)
	}
}

func TestLogStaysSmall(t *testing.T) {
	t.Setenv("LIBRE_MAIL_TRAY_STATE", t.TempDir())
	openLog()
	defer func() { logMu.Lock(); logFile.Close(); logFile = nil; logMu.Unlock() }()
	for i := 0; i < 1000; i++ {
		logf("line %d", i)
	}
	data, err := os.ReadFile(filepath.Join(stateDir(), "libre-mail-tray.log"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(data), "\n"); n > 2*logKeep || !strings.Contains(string(data), "line 999") {
		t.Fatalf("log has %d lines (or lost the newest)", n)
	}
}
