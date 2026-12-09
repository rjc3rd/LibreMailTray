package main

import (
	"errors"
	"fmt"
	"html"
	"sort"
	"strings"
	"sync"
	"time"
)

// Summary is what the tray shows.
type Summary struct {
	Count      int
	Warning    bool
	Stopped    bool // an account is no longer being retried: the warning is red
	NoAccounts bool
	Tooltip    string
	Lines      []string // one line per account for the tray menu
	Mode       string
}

// UI is the tray (or a test stand-in).
type UI interface {
	Update(s Summary)
}

// Notifier shows and closes the one new-mail notification.
type Notifier interface {
	Show(summary, body string, stay bool)
	Close()
}

type acctState struct {
	status       string // "off", "connecting", "ok", "problem"
	problem      *Problem
	problemSince time.Time
	folders      map[string]*FolderInfo
}

type removedAccount struct {
	acct      Account
	baselines map[string]Baseline
	timer     *time.Timer
	undone    bool // set by Undo; the password must then be kept
}

// Hub holds the settings, the latest results from every account and the
// "new since I last clicked" starting points, and keeps the tray up to date.
type Hub struct {
	mu         sync.Mutex
	cfg        *Config
	cfgPath    string
	cfgWarning string
	state      *State
	statePath  string
	accts      map[string]*acctState
	watchers   map[string]*watcher
	pending    []Arrival
	removed    *removedAccount
	ui         UI
	notifier   Notifier
	lastCount  int
	updateNote string // a failed automatic update, for the tray tooltip
	started    bool
}

func newHub(cfg *Config, cfgPath, cfgWarning string, st *State, stPath string) *Hub {
	return &Hub{
		cfg:        cfg,
		cfgPath:    cfgPath,
		cfgWarning: cfgWarning,
		state:      st,
		statePath:  stPath,
		accts:      map[string]*acctState{},
		watchers:   map[string]*watcher{},
	}
}

func (h *Hub) setUI(ui UI, n Notifier) {
	h.mu.Lock()
	h.ui, h.notifier = ui, n
	h.mu.Unlock()
}

// Start launches a watcher for every enabled account.
func (h *Hub) Start() {
	h.mu.Lock()
	h.started = true
	var start []*watcher
	for _, a := range h.cfg.Accounts {
		h.accts[a.ID] = &acctState{status: "off", folders: map[string]*FolderInfo{}}
		if a.Enabled {
			w := newWatcher(a, h)
			h.watchers[a.ID] = w
			h.accts[a.ID].status = "connecting"
			start = append(start, w)
		}
	}
	h.mu.Unlock()
	for _, w := range start {
		go w.run()
	}
	h.refresh()
	go func() {
		// Re-check every 30 seconds whether a quiet problem has lasted long
		// enough to show the warning.
		for range time.Tick(30 * time.Second) {
			h.refresh()
		}
	}()
}

// Stop ends every connection, finishes a pending account removal and saves.
func (h *Hub) Stop() {
	h.mu.Lock()
	ws := h.watchers
	h.watchers = map[string]*watcher{}
	r := h.removed
	h.removed = nil
	h.mu.Unlock()
	var wg sync.WaitGroup
	for _, w := range ws {
		wg.Add(1)
		go func(w *watcher) {
			defer wg.Done()
			done := make(chan struct{})
			go func() { w.Stop(); close(done) }()
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}(w)
	}
	wg.Wait()
	if r != nil {
		r.timer.Stop()
		if err := deletePassword(r.acct.ID); err != nil {
			logf("could not delete the password of removed account %s: %v", r.acct.ID, err)
		}
	}
	h.mu.Lock()
	h.saveStateLocked()
	h.mu.Unlock()
}

func (h *Hub) saveStateLocked() {
	if err := saveState(h.statePath, h.state); err != nil {
		logf("could not save state: %v", err)
	}
}

func (h *Hub) Config() *Config {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.cfg.clone()
}

// UpdateConfig changes the settings through fn, saves them and restarts the
// connections whose account changed.
func (h *Hub) UpdateConfig(fn func(c *Config) error) error {
	h.mu.Lock()
	next := h.cfg.clone()
	if err := fn(next); err != nil {
		h.mu.Unlock()
		return err
	}
	next.normalize()
	if err := saveConfig(h.cfgPath, next); err != nil {
		h.mu.Unlock()
		return fmt.Errorf("The settings could not be saved: %v", err)
	}
	old := h.cfg
	h.cfg = next
	h.cfgWarning = ""
	modeChanged := old.Prefs.BadgeMode != next.Prefs.BadgeMode
	h.mu.Unlock()
	h.applyAccounts(old, next)
	if modeChanged {
		h.mu.Lock()
		h.pending = nil
		h.mu.Unlock()
	}
	h.refresh()
	return nil
}

func sameAccount(a, b Account) bool {
	if a.Host != b.Host || a.Port != b.Port || a.Security != b.Security || a.Username != b.Username ||
		a.Enabled != b.Enabled || a.Name != b.Name || len(a.Folders) != len(b.Folders) {
		return false
	}
	for i := range a.Folders {
		if a.Folders[i] != b.Folders[i] {
			return false
		}
	}
	return true
}

// applyAccounts stops the watchers of removed or changed accounts and starts
// new ones. Watchers are stopped outside the lock, because they report to it.
func (h *Hub) applyAccounts(old, next *Config) {
	h.mu.Lock()
	var stop []*watcher
	keep := map[string]bool{}
	for _, a := range next.Accounts {
		if o, _ := old.account(a.ID); o != nil && sameAccount(*o, a) {
			keep[a.ID] = true
		}
	}
	for id, w := range h.watchers {
		if !keep[id] {
			stop = append(stop, w)
			delete(h.watchers, id)
		}
	}
	// Forget results and baselines that belong to nothing any more.
	live := map[string]map[string]bool{}
	for _, a := range next.Accounts {
		live[a.ID] = map[string]bool{}
		for _, f := range a.Folders {
			live[a.ID][f] = true
		}
	}
	for id := range h.accts {
		if live[id] == nil {
			delete(h.accts, id)
		}
	}
	dirty := false
	for id, folders := range h.state.Baselines {
		if live[id] == nil {
			if h.removed == nil || h.removed.acct.ID != id {
				delete(h.state.Baselines, id)
				dirty = true
			}
			continue
		}
		for f := range folders {
			if !live[id][f] {
				delete(folders, f)
				dirty = true
			}
		}
	}
	if dirty {
		h.saveStateLocked()
	}
	h.mu.Unlock()

	for _, w := range stop {
		w.Stop()
	}

	h.mu.Lock()
	var start []*watcher
	if h.started {
		for _, a := range next.Accounts {
			if keep[a.ID] {
				continue
			}
			st := &acctState{status: "off", folders: map[string]*FolderInfo{}}
			h.accts[a.ID] = st
			if a.Enabled {
				st.status = "connecting"
				w := newWatcher(a, h)
				h.watchers[a.ID] = w
				start = append(start, w)
			}
		}
	}
	h.mu.Unlock()
	for _, w := range start {
		go w.run()
	}
}

// RestartAccount reconnects one account (after its password changed).
func (h *Hub) RestartAccount(id string) {
	h.mu.Lock()
	w := h.watchers[id]
	h.mu.Unlock()
	if w != nil {
		w.Wake(true)
	}
}

// CheckNow asks every account to look for mail at once.
func (h *Hub) CheckNow() { h.wakeAll(false) }

// Reconnect drops and reopens every connection (after the laptop wakes up).
func (h *Hub) Reconnect() { h.wakeAll(true) }

func (h *Hub) wakeAll(reconnect bool) {
	h.mu.Lock()
	ws := make([]*watcher, 0, len(h.watchers))
	for _, w := range h.watchers {
		ws = append(ws, w)
	}
	h.mu.Unlock()
	for _, w := range ws {
		w.Wake(reconnect)
	}
}

// RemoveAccount removes an account at once but keeps its password for two
// minutes, so Undo can bring it back.
func (h *Hub) RemoveAccount(id string) error {
	var a Account
	h.mu.Lock()
	saved := h.state.Baselines[id]
	h.mu.Unlock()
	err := h.UpdateConfig(func(c *Config) error {
		acct, i := c.account(id)
		if acct == nil {
			return errors.New("This account no longer exists. Reload the page.")
		}
		a = *acct
		c.Accounts = append(c.Accounts[:i], c.Accounts[i+1:]...)
		return nil
	})
	if err != nil {
		return err
	}
	h.mu.Lock()
	prev := h.removed
	r := &removedAccount{acct: a, baselines: saved}
	r.timer = time.AfterFunc(2*time.Minute, func() { h.finishRemoval(r) })
	h.removed = r
	delete(h.state.Baselines, id)
	h.saveStateLocked()
	h.mu.Unlock()
	if prev != nil {
		prev.timer.Stop()
		h.finishRemoval(prev)
	}
	h.refresh()
	return nil
}

func (h *Hub) finishRemoval(r *removedAccount) {
	h.mu.Lock()
	if h.removed == r {
		h.removed = nil
	}
	undone := r.undone
	h.mu.Unlock()
	if undone {
		// Undo won the race with the timer: the account is back, so its
		// password stays.
		return
	}
	if err := deletePassword(r.acct.ID); err != nil {
		logf("could not delete the password of removed account %s: %v", r.acct.ID, err)
	}
}

// UndoRemove puts the most recently removed account back.
func (h *Hub) UndoRemove(id string) error {
	h.mu.Lock()
	r := h.removed
	if r == nil || r.acct.ID != id {
		h.mu.Unlock()
		return errors.New("This account can no longer be restored, because its password has already been removed. Add the account again.")
	}
	r.timer.Stop()
	r.undone = true
	h.removed = nil
	if r.baselines != nil {
		h.state.Baselines[id] = r.baselines
	}
	h.mu.Unlock()
	return h.UpdateConfig(func(c *Config) error {
		c.Accounts = append(c.Accounts, r.acct)
		return nil
	})
}

func (h *Hub) RemovedAccount() *Account {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.removed == nil {
		return nil
	}
	a := h.removed.acct
	return &a
}

func (h *Hub) setConnecting(id string) {
	h.mu.Lock()
	if st := h.accts[id]; st != nil && st.problem == nil {
		st.status = "connecting"
	}
	h.mu.Unlock()
	h.refresh()
}

func (h *Hub) setProblem(id string, p *Problem) {
	h.mu.Lock()
	if st := h.accts[id]; st != nil {
		if st.problem == nil || st.problem.Kind != p.Kind {
			if st.problem == nil {
				st.problemSince = time.Now()
			}
		}
		st.problem = p
		st.status = "problem"
	}
	h.mu.Unlock()
	h.refresh()
}

// report takes the results of a check from a watcher.
func (h *Hub) report(id string, results map[string]*FolderInfo, arrivals []Arrival) {
	h.mu.Lock()
	st := h.accts[id]
	acct, _ := h.cfg.account(id)
	if st == nil || acct == nil {
		h.mu.Unlock()
		return
	}
	st.status = "ok"
	st.problem = nil
	st.problemSince = time.Time{}
	if h.state.Baselines[id] == nil {
		h.state.Baselines[id] = map[string]Baseline{}
	}
	dirty := false
	for f, info := range results {
		st.folders[f] = info
		if info.Problem != "" {
			continue
		}
		b, ok := h.state.Baselines[id][f]
		if !ok || b.UIDValidity != info.UIDValidity {
			// First look at this folder (or the server renumbered it): the
			// count of new mail starts here.
			h.state.Baselines[id][f] = Baseline{UIDValidity: info.UIDValidity, UID: info.UIDNext}
			dirty = true
		}
	}
	if dirty {
		h.saveStateLocked()
	}
	notify := h.cfg.Prefs.Notify && len(arrivals) > 0
	if len(arrivals) > 0 {
		h.pending = append(h.pending, arrivals...)
		if len(h.pending) > 50 {
			h.pending = h.pending[len(h.pending)-50:]
		}
	}
	h.mu.Unlock()
	s := h.refresh()
	if notify && s.Count > 0 {
		h.showNotification(s.Count)
	}
}

// Click is called when the tray icon is clicked: in "since I last clicked"
// mode the count starts again from zero. Nothing changes on the server.
func (h *Hub) Click() {
	h.mu.Lock()
	if h.cfg.Prefs.BadgeMode == BadgeSinceClick {
		for id, st := range h.accts {
			if h.state.Baselines[id] == nil {
				h.state.Baselines[id] = map[string]Baseline{}
			}
			for f, info := range st.folders {
				if info.Problem == "" {
					h.state.Baselines[id][f] = Baseline{UIDValidity: info.UIDValidity, UID: info.UIDNext}
				}
			}
		}
		h.saveStateLocked()
	}
	h.pending = nil
	n := h.notifier
	h.mu.Unlock()
	if n != nil {
		n.Close()
	}
	h.refresh()
}

func (h *Hub) showNotification(count int) {
	h.mu.Lock()
	n := h.notifier
	prefs := h.cfg.Prefs
	pending := append([]Arrival(nil), h.pending...)
	multi := len(h.cfg.Accounts) > 1
	names := map[string]string{}
	for _, a := range h.cfg.Accounts {
		names[a.ID] = a.DisplayName()
	}
	h.mu.Unlock()
	if n == nil {
		return
	}
	title, body := notificationText(count, prefs, pending, multi, names)
	n.Show(title, body, prefs.NotifyStay)
}

func notificationText(count int, prefs Prefs, pending []Arrival, multi bool, names map[string]string) (string, string) {
	var title string
	switch {
	case prefs.BadgeMode == BadgeUnread && count == 1:
		title = "1 unread message"
	case prefs.BadgeMode == BadgeUnread:
		title = fmt.Sprintf("%d unread messages", count)
	case count == 1:
		title = "1 new message"
	default:
		title = fmt.Sprintf("%d new messages", count)
	}
	// Newest first, at most three lines.
	var lines []string
	shown := 0
	for i := len(pending) - 1; i >= 0 && shown < 3; i-- {
		a := pending[i]
		var line string
		if prefs.NotifyDetails {
			from := strings.TrimSpace(a.From)
			subj := strings.TrimSpace(a.Subject)
			if subj == "" {
				subj = "(no subject)"
			}
			if from != "" {
				line = from + ": " + subj
			} else {
				line = subj
			}
		}
		if multi {
			acct := names[a.AccountID]
			if line == "" {
				line = "New message in " + acct
			} else {
				line += " (" + acct + ")"
			}
		}
		if line == "" {
			continue
		}
		lines = append(lines, html.EscapeString(oneLine(line, 90)))
		shown++
	}
	if more := len(pending) - shown; shown > 0 && more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	if len(lines) == 0 {
		lines = append(lines, "Click to open your mail program.")
	}
	return title, strings.Join(lines, "\n")
}

func oneLine(s string, max int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) > max {
		return string(r[:max-1]) + "…"
	}
	return s
}

// refresh recomputes the summary and passes it to the tray. It also closes
// the notification when nothing is left to report.
func (h *Hub) refresh() Summary {
	h.mu.Lock()
	s := h.summaryLocked()
	ui, n := h.ui, h.notifier
	dropped := s.Count == 0 && h.lastCount > 0
	h.lastCount = s.Count
	if dropped {
		h.pending = nil
	}
	h.mu.Unlock()
	if ui != nil {
		ui.Update(s)
	}
	if dropped && n != nil {
		n.Close()
	}
	return s
}

// shortProblem is the few words shown in the tray menu for a problem.
var shortProblem = map[string]string{
	"password-missing":     "no password saved",
	"keyring":              "password store locked",
	"too-many-connections": "too many connections",
	"login":                "login not accepted",
	"login-other":          "login not accepted",
	"unavailable":          "server temporarily unavailable",
	"login-disabled":       "check the security setting",
	"no-starttls":          "check the security setting",
	"not-tls":              "check the security setting",
	"unknown-server":       "server not found",
	"certificate":          "certificate problem",
	"refused":              "connection refused",
	"offline":              "no internet connection",
	"dropped":              "reconnecting…",
	"connect":              "cannot connect",
	"other":                "connection problem",
}

func (st *acctState) showsWarning(now time.Time) bool {
	if st.problem == nil {
		for _, f := range st.folders {
			if f.Problem != "" {
				return true
			}
		}
		return false
	}
	return !st.problem.Quiet || now.Sub(st.problemSince) > quietFor
}

// stale reports whether an account's last known count should no longer be
// shown: it has a problem that is shown as a warning.
func (st *acctState) stale(now time.Time) bool {
	return st.problem != nil && st.showsWarning(now)
}

func (h *Hub) countLocked(a *Account, st *acctState) (int, bool) {
	total := 0
	any := false
	for _, f := range a.Folders {
		info := st.folders[f]
		if info == nil || info.Problem != "" {
			continue
		}
		any = true
		b, ok := h.state.Baselines[a.ID][f]
		ok = ok && b.UIDValidity == info.UIDValidity
		total += countNew(h.cfg.Prefs.BadgeMode, info.Unseen, b, ok)
	}
	return total, any
}

func (h *Hub) summaryLocked() Summary {
	now := time.Now()
	s := Summary{Mode: h.cfg.Prefs.BadgeMode}
	enabled := 0
	noun := "new"
	if s.Mode == BadgeUnread {
		noun = "unread"
	}
	var problems []string
	for i := range h.cfg.Accounts {
		a := &h.cfg.Accounts[i]
		st := h.accts[a.ID]
		name := a.DisplayName()
		if !a.Enabled {
			s.Lines = append(s.Lines, name+": not watched")
			continue
		}
		enabled++
		if st == nil {
			s.Lines = append(s.Lines, name+": starting…")
			continue
		}
		n, any := h.countLocked(a, st)
		warn := st.showsWarning(now)
		if warn {
			s.Warning = true
		}
		if st.problem != nil && st.problem.Stopped {
			s.Stopped = true
		}
		if st.stale(now) {
			// The account has been cut off for a while, so its last count
			// may no longer be true (mail read, moved or deleted since).
			n = 0
		}
		s.Count += n
		var line string
		switch {
		case st.problem != nil && (warn || !any):
			short := shortProblem[st.problem.Kind]
			if !warn {
				short = "connecting…"
			}
			if st.problem.GaveUp {
				short += ", stopped trying"
			}
			line = name + ": " + short
			if warn {
				problems = append(problems, name+": "+short)
			}
		case !any:
			line = name + ": connecting…"
		case n == 0:
			line = name + ": no " + noun + " mail"
		default:
			line = fmt.Sprintf("%s: %d %s", name, n, noun)
		}
		if st.problem == nil && warn {
			line += " (a folder could not be opened)"
			problems = append(problems, name+": a folder could not be opened")
		}
		s.Lines = append(s.Lines, line)
	}
	s.NoAccounts = enabled == 0
	switch {
	case len(h.cfg.Accounts) == 0:
		s.Tooltip = "No mail accounts yet. Right-click and choose Settings to add one."
	case enabled == 0:
		s.Tooltip = "No account is being watched. Right-click and choose Settings."
	case s.Count == 0:
		s.Tooltip = "No " + noun + " mail"
	case s.Count == 1:
		s.Tooltip = "1 " + noun + " message"
	default:
		s.Tooltip = fmt.Sprintf("%d %s messages", s.Count, noun)
	}
	if len(problems) > 0 {
		sort.Strings(problems)
		s.Tooltip += "\n" + strings.Join(problems, "\n")
		if !h.cfg.Prefs.AutoUpdate {
			// The problem may be one a newer version handles better.
			if h.state.LatestSeen != "" && newerVersion(h.state.LatestSeen, version) {
				s.Tooltip += "\nVersion " + h.state.LatestSeen + " is available and may fix this. Open Settings to install it."
			} else {
				s.Tooltip += "\nAutomatic updates are turned off. A newer version may fix this, so open Settings and click Check for updates."
			}
		}
	}
	if h.updateNote != "" {
		s.Warning = true
		s.Tooltip += "\nUpdate: " + h.updateNote + ". Settings has the details."
	}
	return s
}

// AccountView is one account as the Settings page shows it.
type AccountView struct {
	Account
	HasPassword bool         `json:"hasPassword"`
	Status      string       `json:"status"`
	Problem     *Problem     `json:"problem"`
	Count       int          `json:"count"`
	Folders     []FolderView `json:"folderStatus"`
}

type FolderView struct {
	Name    string `json:"name"`
	Count   int    `json:"count"`
	Problem string `json:"problem,omitempty"`
}

// Snapshot returns everything the Settings page shows about the accounts.
func (h *Hub) Snapshot(withPasswords bool) (cfg *Config, views []AccountView, warning string, s Summary) {
	h.mu.Lock()
	cfg = h.cfg.clone()
	warning = h.cfgWarning
	s = h.summaryLocked()
	now := time.Now()
	for i := range cfg.Accounts {
		a := cfg.Accounts[i]
		v := AccountView{Account: a, Status: "off"}
		if st := h.accts[a.ID]; st != nil {
			v.Status = st.status
			if st.problem != nil {
				p := *st.problem
				v.Problem = &p
				if st.problem.Quiet && !st.showsWarning(now) {
					v.Status = "connecting"
					v.Problem = nil
				}
			}
			v.Count, _ = h.countLocked(&a, st)
			if st.stale(now) {
				v.Count = 0
			}
			for _, f := range a.Folders {
				fv := FolderView{Name: f}
				if info := st.folders[f]; info != nil {
					fv.Problem = info.Problem
					if info.Problem == "" {
						b, ok := h.state.Baselines[a.ID][f]
						fv.Count = countNew(cfg.Prefs.BadgeMode, info.Unseen, b, ok && b.UIDValidity == info.UIDValidity)
					}
				}
				v.Folders = append(v.Folders, fv)
			}
		}
		views = append(views, v)
	}
	h.mu.Unlock()
	if withPasswords {
		for i := range views {
			_, err := getPassword(views[i].ID)
			views[i].HasPassword = err == nil
		}
	}
	return
}

// UpdateState returns the update part of the saved state.
func (h *Hub) UpdateState() State {
	h.mu.Lock()
	defer h.mu.Unlock()
	return State{LastVersion: h.state.LastVersion, UpdatedFrom: h.state.UpdatedFrom, UpdatedAt: h.state.UpdatedAt,
		LastUpdateCheck: h.state.LastUpdateCheck, LatestSeen: h.state.LatestSeen}
}

// RecordUpdateCheck saves when the last update check worked and what it found.
func (h *Hub) RecordUpdateCheck(t time.Time, latest string) {
	h.mu.Lock()
	h.state.LastUpdateCheck, h.state.LatestSeen = t, latest
	h.saveStateLocked()
	h.mu.Unlock()
}

// RecordVersion notes the running version and returns the previous one when
// it was different ("" on the first start).
func (h *Hub) RecordVersion(v string) (from string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.state.LastVersion == v {
		return ""
	}
	from = h.state.LastVersion
	h.state.LastVersion = v
	if from != "" && newerVersion(v, from) {
		h.state.UpdatedFrom, h.state.UpdatedAt = from, time.Now()
	} else {
		h.state.UpdatedFrom, h.state.UpdatedAt = "", time.Time{}
	}
	h.saveStateLocked()
	return from
}

// SetUpdateNote shows (or clears, with "") a failed update in the tray.
func (h *Hub) SetUpdateNote(note string) {
	h.mu.Lock()
	changed := h.updateNote != note
	h.updateNote = note
	h.mu.Unlock()
	if changed {
		h.refresh()
	}
}
