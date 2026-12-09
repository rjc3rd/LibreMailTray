package main

import (
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// FolderInfo is what one check of a folder found.
type FolderInfo struct {
	UIDValidity uint32
	UIDNext     uint32
	Unseen      []uint32
	Problem     string // set when the folder could not be opened
}

// Arrival is one newly arrived unread message, for the notification text.
type Arrival struct {
	AccountID string
	Folder    string
	UID       uint32
	From      string
	Subject   string
}

const (
	commandTimeout = 60 * time.Second
	idleRestart    = 10 * time.Minute
)

// How often folders other than the first are checked, and how long to wait
// for a server to answer at all (both shorter in tests).
var (
	extraFolderPoll = 60 * time.Second
	dialTimeout     = 20 * time.Second
)

// The IMAP library's own messages repeat errors this program already
// reports in plain words.
var quietLog = log.New(io.Discard, "", 0)

// For tests: lets the test server's address be used without a certificate check.
var testTLSConfig *tls.Config

// watcher keeps one connection to one account. The first watched folder is
// watched with IDLE (the server tells us at once about changes); the other
// folders are checked about once a minute over the same connection.
type watcher struct {
	acct   Account
	hub    *Hub
	wake   chan bool // true = drop the connection and reconnect
	stop   chan struct{}
	done   chan struct{}
	known  map[string]Baseline // highest UID seen so far per folder, to spot arrivals
	idling atomic.Bool
}

func newWatcher(a Account, h *Hub) *watcher {
	return &watcher{
		acct:  a,
		hub:   h,
		wake:  make(chan bool, 1),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
		known: map[string]Baseline{},
	}
}

func (w *watcher) Wake(reconnect bool) {
	select {
	case w.wake <- reconnect:
	default:
		if reconnect {
			// A plain wake is already waiting; make sure the reconnect wins.
			select {
			case <-w.wake:
			default:
			}
			select {
			case w.wake <- true:
			default:
			}
		}
	}
}

func (w *watcher) Stop() {
	close(w.stop)
	<-w.done
}

func (w *watcher) stopped() bool {
	select {
	case <-w.stop:
		return true
	default:
		return false
	}
}

func (w *watcher) run() {
	defer close(w.done)
	attempt := 0
	// When the current run of failed tries began (zero while connected).
	// It uses the program's own clock, which stands still while the laptop
	// sleeps, so "a whole day" means a day of trying.
	var failingSince time.Time
	for {
		w.hub.setConnecting(w.acct.ID)
		connected, err := w.session()
		if w.stopped() {
			return
		}
		if connected {
			attempt = 0
			failingSince = time.Time{}
		}
		prob := explain(err, &w.acct)
		if prob == nil { // asked to reconnect
			continue
		}
		if failingSince.IsZero() {
			failingSince = time.Now()
		}
		switch {
		case !prob.Retry:
			prob = stopped(prob, false)
		case time.Since(failingSince) >= giveUpAfter:
			// A whole day without success: stop trying by itself. Check for mail now,
			// the laptop waking up or a changed account still try once more.
			prob = stopped(prob, true)
		}
		logf("account %s (%s): %s: %v", w.acct.ID, w.acct.Host, prob.Kind, err)
		w.hub.setProblem(w.acct.ID, prob)
		var timer <-chan time.Time
		var t *time.Timer
		if prob.Retry {
			t = time.NewTimer(retryDelay(prob, attempt))
			timer = t.C
			attempt++
		}
		select {
		case <-w.stop:
			if t != nil {
				t.Stop()
			}
			return
		case <-timer:
		case <-w.wake:
			attempt = 0
		}
		if t != nil {
			t.Stop()
		}
	}
}

// dial opens and logs in a connection for an account. Used by the watcher,
// by Test connection and by the folder list.
func dial(a *Account, password string) (*client.Client, error) {
	c, err := connect(a)
	if err != nil {
		return nil, err
	}
	if err := c.Login(a.Username, password); err != nil {
		c.Terminate()
		return nil, atStage(stageLogin, err)
	}
	return c, nil
}

// connect opens an encrypted connection to the account's server without
// logging in (the settings lookup uses it to check a guessed server).
func connect(a *Account) (*client.Client, error) {
	d := &net.Dialer{Timeout: dialTimeout, KeepAlive: 30 * time.Second}
	addr := net.JoinHostPort(a.Host, strconv.Itoa(a.Port))
	tc := &tls.Config{ServerName: a.Host, MinVersion: tls.VersionTLS12}
	if testTLSConfig != nil {
		tc = testTLSConfig
	} else if os.Getenv("LIBRE_MAIL_TRAY_DEV_INSECURE") == "1" && a.Host == "127.0.0.1" {
		// Development only: accept the practice server's throwaway certificate.
		tc = &tls.Config{InsecureSkipVerify: true}
	}
	var c *client.Client
	var err error
	if a.Security == SecuritySTARTTLS {
		c, err = client.DialWithDialer(d, addr)
		if err != nil {
			return nil, atStage(stageConnect, err)
		}
		c.ErrorLog = quietLog
		c.Timeout = commandTimeout
		ok, err := c.SupportStartTLS()
		if err != nil {
			c.Terminate()
			return nil, atStage(stageConnect, err)
		}
		if !ok {
			c.Terminate()
			return nil, atStage(stageConnect, errNoSTARTTLS)
		}
		if err := c.StartTLS(tc); err != nil {
			c.Terminate()
			return nil, atStage(stageConnect, err)
		}
	} else {
		c, err = client.DialWithDialerTLS(d, addr, tc)
		if err != nil {
			return nil, atStage(stageConnect, err)
		}
		c.ErrorLog = quietLog
		c.Timeout = commandTimeout
	}
	return c, nil
}

// session runs one connection until it fails, is stopped, or a reconnect is
// asked for. connected reports whether the login succeeded.
func (w *watcher) session() (connected bool, err error) {
	password, err := getPassword(w.acct.ID)
	if err != nil {
		return false, err
	}
	c, err := dial(&w.acct, password)
	if err != nil {
		return false, err
	}
	defer c.Terminate()
	connected = true

	updates := make(chan client.Update, 64)
	changed := make(chan struct{}, 1)
	c.Updates = updates
	go func() {
		for range updates {
			if w.idling.Load() {
				select {
				case changed <- struct{}{}:
				default:
				}
			}
		}
	}()
	defer func() {
		// Stop the client first, so nothing writes to updates after it closes.
		c.Terminate()
		<-c.LoggedOut()
		close(updates)
	}()

	primary := w.acct.Folders[0]
	others := w.acct.Folders[1:]
	checkOthers := true
	for {
		results := map[string]*FolderInfo{}
		var arrivals []Arrival
		if checkOthers {
			for _, f := range others {
				info, arr, err := w.checkFolder(c, f)
				if err != nil {
					return true, atStage(stageSession, err)
				}
				results[f] = info
				arrivals = append(arrivals, arr...)
			}
		}
		info, arr, err := w.checkFolder(c, primary)
		if err != nil {
			return true, atStage(stageSession, err)
		}
		results[primary] = info
		arrivals = append(arrivals, arr...)
		w.hub.report(w.acct.ID, results, arrivals)

		// Wait for a change.
		var poll <-chan time.Time
		var pollTimer *time.Timer
		if len(others) > 0 {
			pollTimer = time.NewTimer(extraFolderPoll)
			poll = pollTimer.C
		}
		select {
		case <-changed:
		default:
		}
		stopIdle := make(chan struct{})
		idleDone := make(chan error, 1)
		c.Timeout = 0 // IDLE waits as long as it needs; TCP keep-alive spots dead links
		w.idling.Store(true)
		go func() {
			idleDone <- c.Idle(stopIdle, &client.IdleOptions{LogoutTimeout: idleRestart, PollInterval: extraFolderPoll})
		}()
		checkOthers = false
		reconnect := false
		var idleErr error
		finished := false
		select {
		case <-changed:
			// Let a burst of updates settle before looking.
			time.Sleep(1500 * time.Millisecond)
		case <-poll:
			checkOthers = true
		case r := <-w.wake:
			checkOthers = true
			reconnect = r
		case <-w.stop:
			reconnect = true
		case idleErr = <-idleDone:
			finished = true
		}
		w.idling.Store(false)
		if pollTimer != nil {
			pollTimer.Stop()
		}
		if !finished {
			close(stopIdle)
			idleErr = <-idleDone
		}
		c.Timeout = commandTimeout
		if w.stopped() {
			_ = c.Logout()
			return true, nil
		}
		if idleErr != nil {
			return true, atStage(stageSession, idleErr)
		}
		if finished {
			return true, atStage(stageSession, fmt.Errorf("connection closed"))
		}
		if reconnect {
			_ = c.Logout()
			return true, nil
		}
	}
}

// checkFolder opens a folder read-only (EXAMINE), lists its unread messages
// and fetches sender and subject for the ones that arrived since the last
// look. Only connection-level errors are returned; a missing folder is
// reported in FolderInfo.Problem.
func (w *watcher) checkFolder(c *client.Client, name string) (*FolderInfo, []Arrival, error) {
	st, err := c.Select(name, true)
	if err != nil {
		if isConnectionError(err) {
			return nil, nil, err
		}
		plain := fmt.Sprintf("The folder “%s” could not be opened. It may have been renamed or deleted. Click Choose folders to pick the folders again.", name)
		if !folderMissing(err) {
			plain = fmt.Sprintf("The folder “%s” could not be opened. The server said: %s", name, err.Error())
		}
		return &FolderInfo{Problem: plain}, nil, nil
	}
	crit := imap.NewSearchCriteria()
	crit.WithoutFlags = []string{imap.SeenFlag}
	unseen, err := c.UidSearch(crit)
	if err != nil {
		return nil, nil, err
	}
	next := st.UidNext
	if next == 0 {
		// A few servers leave out UIDNEXT; the highest unseen UID is a safe stand-in.
		for _, u := range unseen {
			if u >= next {
				next = u + 1
			}
		}
	}
	info := &FolderInfo{UIDValidity: st.UidValidity, UIDNext: next, Unseen: unseen}

	var arrivals []Arrival
	prev, seenBefore := w.known[name]
	if seenBefore && prev.UIDValidity == st.UidValidity {
		var fresh []uint32
		for _, u := range unseen {
			if u >= prev.UID {
				fresh = append(fresh, u)
			}
		}
		if len(fresh) > 0 {
			arrivals = w.describe(c, name, fresh)
		}
	}
	if !seenBefore || prev.UIDValidity != st.UidValidity || next > prev.UID {
		w.known[name] = Baseline{UIDValidity: st.UidValidity, UID: next}
	}
	return info, arrivals, nil
}

// describe fetches the envelope (sender and subject) of up to five new
// messages. FETCH ENVELOPE does not mark anything as read.
func (w *watcher) describe(c *client.Client, folder string, uids []uint32) []Arrival {
	out := make([]Arrival, 0, len(uids))
	byUID := map[uint32]int{}
	for _, u := range uids {
		byUID[u] = len(out)
		out = append(out, Arrival{AccountID: w.acct.ID, Folder: folder, UID: u})
	}
	fetch := uids
	if len(fetch) > 5 {
		fetch = fetch[len(fetch)-5:]
	}
	set := new(imap.SeqSet)
	set.AddNum(fetch...)
	ch := make(chan *imap.Message, len(fetch))
	if err := c.UidFetch(set, []imap.FetchItem{imap.FetchEnvelope, imap.FetchUid}, ch); err != nil {
		return out
	}
	for m := range ch {
		i, ok := byUID[m.Uid]
		if !ok || m.Envelope == nil {
			continue
		}
		out[i].Subject = m.Envelope.Subject
		if len(m.Envelope.From) > 0 {
			f := m.Envelope.From[0]
			if f.PersonalName != "" {
				out[i].From = f.PersonalName
			} else {
				out[i].From = f.Address()
			}
		}
	}
	return out
}

func isConnectionError(err error) bool {
	p := explain(err, &Account{})
	return p.Kind == "dropped" || p.Kind == "offline"
}

// listFolders returns every folder name on the account (for Settings).
func listFolders(a *Account, password string) ([]string, error) {
	c, err := dial(a, password)
	if err != nil {
		return nil, err
	}
	defer c.Terminate()
	ch := make(chan *imap.MailboxInfo, 32)
	done := make(chan error, 1)
	go func() { done <- c.List("", "*", ch) }()
	var names []string
	for m := range ch {
		skip := false
		for _, at := range m.Attributes {
			if at == imap.NoSelectAttr {
				skip = true
			}
		}
		if !skip {
			names = append(names, m.Name)
		}
	}
	if err := <-done; err != nil {
		return nil, atStage(stageSession, err)
	}
	_ = c.Logout()
	return names, nil
}

// testAccount logs in, opens the first watched folder read-only and logs out.
func testAccount(a *Account, password string) (int, error) {
	c, err := dial(a, password)
	if err != nil {
		return 0, err
	}
	defer c.Terminate()
	st, err := c.Select(a.Folders[0], true)
	if err != nil {
		return 0, atStage(stageSession, fmt.Errorf("the folder %q could not be opened: %w", a.Folders[0], err))
	}
	_ = c.Logout()
	return int(st.Messages), nil
}
