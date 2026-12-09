package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Automatic updates (since 0.4.0). Libre Mail Tray is installed from a git
// copy of its source (git clone, then packaging/build.sh and
// packaging/install-home.sh). The install script records that folder, and
// the updater does the same three steps a person would: it asks the folder's
// own origin (normally GitHub) for newer version tags with git, moves the
// folder forward to the newest one, builds it and installs it. The install
// script stops this copy and starts the new one. Nothing else is contacted,
// and nothing is downloaded unless a newer version exists.

const (
	updateEvery     = 24 * time.Hour
	updateRetry     = time.Hour // after a check that could not reach the server
	gitTimeout      = 2 * time.Minute
	buildTimeout    = 15 * time.Minute
	updatedNoteDays = 7
)

// UpdateView is what the Settings page shows about updates.
type UpdateView struct {
	Possible    bool      `json:"possible"`          // a source folder with git exists
	Reason      string    `json:"reason,omitempty"`  // why updates are not possible
	Folder      string    `json:"folder,omitempty"`  // the source folder
	Origin      string    `json:"origin,omitempty"`  // where updates come from
	Busy        string    `json:"busy,omitempty"`    // what is happening now
	Latest      string    `json:"latest,omitempty"`  // newest version seen
	Available   bool      `json:"available"`         // Latest is newer than this copy
	Checked     time.Time `json:"checked,omitempty"` // last successful check
	Error       string    `json:"error,omitempty"`   // the last check or install failed
	UpdatedFrom string    `json:"updatedFrom,omitempty"`
	UpdatedAt   time.Time `json:"updatedAt,omitempty"`
	Installing  bool      `json:"installing"` // downloading, building or installing
	Restarting  bool      `json:"restarting"` // the new version is being installed
	Changes     []Change  `json:"changes,omitempty"`
}

// Change is one version's entry in CHANGES.md, for "What changed".
type Change struct {
	Version string   `json:"version"`
	Items   []string `json:"items"`
}

// changesSince reads the CHANGES.md entries newer than from, up to this
// version, from the source folder. Missing or odd files give nothing.
func changesSince(dir, from string) []Change {
	data, err := os.ReadFile(filepath.Join(dir, "CHANGES.md"))
	if err != nil {
		return nil
	}
	var out []Change
	var cur *Change
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, "## ") {
			cur = nil
			v := strings.Fields(strings.TrimPrefix(line, "## "))
			if len(v) > 0 && newerVersion(v[0], from) && !newerVersion(v[0], version) {
				out = append(out, Change{Version: v[0]})
				cur = &out[len(out)-1]
			}
			continue
		}
		if cur == nil {
			continue
		}
		t := strings.TrimSpace(line)
		switch {
		case t == "":
			if n := len(cur.Items); n > 0 && cur.Items[n-1] != "" {
				cur.Items = append(cur.Items, "")
			}
		case strings.HasPrefix(t, "- "):
			cur.Items = append(cur.Items, strings.TrimPrefix(t, "- "))
		case len(cur.Items) > 0 && cur.Items[len(cur.Items)-1] != "":
			cur.Items[len(cur.Items)-1] += " " + t
		default:
			cur.Items = append(cur.Items, t)
		}
	}
	for i := range out {
		items := out[i].Items[:0]
		for _, it := range out[i].Items {
			if it != "" {
				items = append(items, it)
			}
		}
		out[i].Items = items
	}
	return out
}

type updater struct {
	app *App

	mu          sync.Mutex
	busy        string
	latest      string
	available   bool
	err         string
	installing  bool
	pending     string // found automatically, waiting for Settings to close
	lastTry     time.Time
	restarting  bool
	origin      map[string]string // source folder → its origin address
	sourceDir   string            // "" = read from the install record
	run         func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error)
	startDetach func(dir string, env []string, logPath string, name string, args ...string) error
}

func newUpdater(app *App) *updater {
	return &updater{app: app, run: runCmd, startDetach: startDetached}
}

// installRecord is the file install-home.sh writes with the source folder.
func installRecord() string {
	d := os.Getenv("XDG_DATA_HOME")
	if d == "" {
		d = filepath.Join(os.Getenv("HOME"), ".local", "share")
	}
	return filepath.Join(d, "libre-mail-tray", "installed-from")
}

func (u *updater) folder() string {
	if u.sourceDir != "" {
		return u.sourceDir
	}
	if d := os.Getenv("LIBRE_MAIL_TRAY_SOURCE"); d != "" {
		return d
	}
	data, err := os.ReadFile(installRecord())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

// gitEnv keeps git from ever waiting for a password or a key passphrase.
func gitEnv() []string {
	return append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes", "LC_ALL=C")
}

func runCmd(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		err = fmt.Errorf("took too long and was stopped")
	}
	return out.Bytes(), err
}

// startDetached starts the install script in its own session, so it keeps
// running after it stops this copy of the program.
func startDetached(dir string, env []string, logPath string, name string, args ...string) error {
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = f
	cmd.Stderr = f
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

// check finds out whether updates are possible here, without the network.
func (u *updater) check() (dir, reason string) {
	dir = u.folder()
	if dir == "" {
		return "", "This copy was not installed with packaging/install-home.sh, so Libre Mail Tray does not know where its source folder is. To update it, follow the steps in the README."
	}
	if _, err := os.Stat(filepath.Join(dir, "packaging", "install-home.sh")); err != nil {
		return dir, fmt.Sprintf("The folder Libre Mail Tray was installed from (%s) no longer exists or has moved. To update it, download Libre Mail Tray again and install it as the README describes. Updates then work automatically again.", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
		return dir, fmt.Sprintf("The folder Libre Mail Tray was installed from (%s) was not downloaded with git, so it cannot be updated automatically. To update, download it again with git clone, as the README describes.", dir)
	}
	if _, err := exec.LookPath("git"); err != nil {
		return dir, "Git is not installed, so Libre Mail Tray cannot download updates. You can install it with the command sudo apt install git."
	}
	return dir, ""
}

// View returns the update status for the Settings page.
func (u *updater) View() UpdateView {
	dir, reason := u.check()
	st := u.app.hub.UpdateState()
	u.mu.Lock()
	defer u.mu.Unlock()
	v := UpdateView{
		Possible:   reason == "",
		Reason:     reason,
		Folder:     dir,
		Busy:       u.busy,
		Latest:     u.latest,
		Available:  u.available,
		Checked:    st.LastUpdateCheck,
		Error:      u.err,
		Installing: u.installing,
		Restarting: u.restarting,
	}
	if v.Latest == "" && st.LatestSeen != "" {
		v.Latest = st.LatestSeen
		v.Available = newerVersion(st.LatestSeen, version)
	}
	if st.UpdatedFrom != "" && time.Since(st.UpdatedAt) < updatedNoteDays*24*time.Hour {
		v.UpdatedFrom, v.UpdatedAt = st.UpdatedFrom, st.UpdatedAt
	}
	if reason == "" {
		if o, ok := u.origin[dir]; ok {
			v.Origin = o
		} else {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			out, err := u.run(ctx, dir, gitEnv(), "git", "remote", "get-url", "origin")
			cancel()
			if err == nil {
				v.Origin = strings.TrimSpace(string(out))
				if u.origin == nil {
					u.origin = map[string]string{}
				}
				u.origin[dir] = v.Origin
			}
		}
		if v.UpdatedFrom != "" {
			v.Changes = changesSince(dir, v.UpdatedFrom)
		}
	}
	return v
}

// Available returns the newer version, if one is known.
func (u *updater) Available() string {
	v := u.View()
	if v.Available {
		return v.Latest
	}
	return ""
}

var versionTag = regexp.MustCompile(`refs/tags/v(\d+)\.(\d+)\.(\d+)$`)

func parseVersion(s string) ([3]int, bool) {
	var v [3]int
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// newerVersion reports whether a is a later version than b.
func newerVersion(a, b string) bool {
	va, ok1 := parseVersion(a)
	vb, ok2 := parseVersion(b)
	if !ok1 || !ok2 {
		return false
	}
	for i := 0; i < 3; i++ {
		if va[i] != vb[i] {
			return va[i] > vb[i]
		}
	}
	return false
}

// newestTag picks the highest vX.Y.Z tag from git ls-remote output.
func newestTag(out []byte) string {
	best := ""
	for _, line := range strings.Split(string(out), "\n") {
		m := versionTag.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		v := m[1] + "." + m[2] + "." + m[3]
		if best == "" || newerVersion(v, best) {
			best = v
		}
	}
	return best
}

// plainGitError turns git's answer into plain words.
func plainGitError(out []byte, err error) string {
	l := strings.ToLower(string(out))
	switch {
	case strings.Contains(l, "could not resolve host"), strings.Contains(l, "unable to access"),
		strings.Contains(l, "network is unreachable"), strings.Contains(l, "connection timed out"),
		strings.Contains(l, "failed to connect"), strings.Contains(err.Error(), "took too long"):
		return "The update server could not be reached. The internet connection may be down; Libre Mail Tray will try again later."
	case strings.Contains(l, "repository not found"), strings.Contains(l, "error: 404"), strings.Contains(l, "returned error: 404"):
		return "The place this copy came from no longer has Libre Mail Tray. The README on GitHub describes how to download it again."
	case strings.Contains(l, "permission denied"), strings.Contains(l, "authentication"):
		return "The update server asked for a login, so Libre Mail Tray could not check for updates. This happens when the folder was downloaded with an SSH or private address."
	}
	return "Libre Mail Tray could not check for updates: " + lastLines(out, 2)
}

func lastLines(out []byte, n int) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	s := strings.TrimSpace(strings.Join(lines, " "))
	if s == "" {
		return "no details were given."
	}
	return s
}

func (u *updater) setBusy(s string) {
	u.mu.Lock()
	u.busy = s
	u.mu.Unlock()
}

// Check asks the source folder's origin for the newest version. It changes
// nothing on the computer except the record of when it last checked.
func (u *updater) Check() error {
	dir, reason := u.check()
	if reason != "" {
		return errors.New(reason)
	}
	u.mu.Lock()
	if u.busy != "" || u.restarting {
		u.mu.Unlock()
		return nil
	}
	u.busy = "Checking for updates…"
	u.lastTry = time.Now()
	u.mu.Unlock()
	defer u.setBusy("")

	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	out, err := u.run(ctx, dir, gitEnv(), "git", "ls-remote", "--tags", "--refs", "origin")
	if err != nil {
		msg := plainGitError(out, err)
		logf("update check failed: %v: %s", err, lastLines(out, 3))
		u.mu.Lock()
		u.err = msg
		u.mu.Unlock()
		u.app.hub.SetUpdateNote("")
		return errors.New(msg)
	}
	latest := newestTag(out)
	if latest == "" {
		latest = version
	}
	u.mu.Lock()
	u.latest = latest
	u.available = newerVersion(latest, version)
	u.err = ""
	u.mu.Unlock()
	u.app.hub.RecordUpdateCheck(time.Now(), latest)
	u.app.hub.SetUpdateNote("")
	return nil
}

// findGo looks for the Go compiler, also in the usual places a desktop
// session's PATH may not include.
func findGo() string {
	if p, err := exec.LookPath("go"); err == nil {
		return p
	}
	home := os.Getenv("HOME")
	for _, p := range []string{"/usr/local/go/bin/go", "/usr/lib/go/bin/go", filepath.Join(home, "go", "bin", "go"),
		filepath.Join(home, ".local", "go", "bin", "go"), filepath.Join(home, "sdk", "go", "bin", "go")} {
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
			return p
		}
	}
	return ""
}

// Install moves the source folder forward to the newest version, builds it
// and starts the install script, which restarts the program. On success this
// copy is stopped by the script soon after Install returns.
func (u *updater) Install() error {
	dir, reason := u.check()
	if reason != "" {
		return errors.New(reason)
	}
	seen := u.app.hub.UpdateState().LatestSeen
	u.mu.Lock()
	target := u.latest
	if target == "" {
		target = seen // found by a check before the last restart
	}
	if u.busy != "" || u.restarting {
		u.mu.Unlock()
		return errors.New("An update is already in progress.")
	}
	if target == "" || !newerVersion(target, version) {
		u.mu.Unlock()
		return errors.New("There is no newer version to install. Click Check for updates first.")
	}
	u.busy = fmt.Sprintf("Downloading version %s…", target)
	u.installing = true
	u.lastTry = time.Now()
	u.mu.Unlock()
	defer func() {
		u.mu.Lock()
		u.installing = u.restarting
		u.mu.Unlock()
	}()

	fail := func(msg string, out []byte, err error) error {
		logf("update to %s failed: %s (%v) %s", target, msg, err, lastLines(out, 5))
		u.mu.Lock()
		u.busy = ""
		u.err = msg
		u.mu.Unlock()
		u.app.hub.SetUpdateNote(fmt.Sprintf("version %s could not be installed", target))
		return errors.New(msg)
	}

	goBin := findGo()
	if goBin == "" {
		return fail(fmt.Sprintf("Version %s could not be installed because the Go compiler, which builds Libre Mail Tray from its source, was not found. Install it (sudo apt install golang-go), and Libre Mail Tray will try again.", target), nil, errors.New("go not found"))
	}
	env := gitEnv()
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	if out, err := u.run(ctx, dir, env, "git", "status", "--porcelain", "--untracked-files=no"); err != nil || len(bytes.TrimSpace(out)) > 0 {
		return fail(fmt.Sprintf("Version %s was not installed because files in the folder %s were changed by hand. Libre Mail Tray never overwrites your own changes; to update, follow the steps in the README.", target, dir), out, err)
	}
	if out, err := u.run(ctx, dir, env, "git", "symbolic-ref", "-q", "HEAD"); err != nil {
		return fail(fmt.Sprintf("Version %s was not installed because the folder %s is not on a branch. To update, follow the steps in the README.", target, dir), out, err)
	}
	if out, err := u.run(ctx, dir, env, "git", "fetch", "--quiet", "--tags", "origin"); err != nil {
		return fail(plainGitError(out, err), out, err)
	}
	if out, err := u.run(ctx, dir, env, "git", "merge", "--ff-only", "--quiet", "refs/tags/v"+target); err != nil {
		return fail(fmt.Sprintf("Version %s was not installed because the folder %s has history of its own that cannot simply be moved forward. To update, follow the steps in the README.", target, dir), out, err)
	}

	u.setBusy(fmt.Sprintf("Building version %s… This takes about a minute.", target))
	benv := append(env, "PATH="+filepath.Dir(goBin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	bctx, bcancel := context.WithTimeout(context.Background(), buildTimeout)
	defer bcancel()
	if out, err := u.run(bctx, dir, benv, "sh", "packaging/build.sh"); err != nil {
		return fail(fmt.Sprintf("Version %s was downloaded but could not be built, so the current version keeps running. The log in %s has the details.", target, stateDir()), out, err)
	}
	vctx, vcancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer vcancel()
	out, err := u.run(vctx, dir, env, filepath.Join(dir, "dist", "libre-mail-tray"), "--version")
	if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), " "+target) {
		return fail(fmt.Sprintf("Version %s was built, but the result did not report the expected version, so it was not installed.", target), out, err)
	}

	u.mu.Lock()
	u.busy = fmt.Sprintf("Installing version %s. Libre Mail Tray restarts in a moment.", target)
	u.restarting = true
	u.mu.Unlock()
	logf("installing version %s from %s", target, dir)
	// The install script stops this copy, replaces the program and starts
	// the new version. Its output goes to update.log in the state folder.
	if err := u.startDetach(dir, env, filepath.Join(stateDir(), "update.log"), "sh", "packaging/install-home.sh"); err != nil {
		u.mu.Lock()
		u.restarting = false
		u.mu.Unlock()
		return fail(fmt.Sprintf("Version %s was built but could not be installed: %v", target, err), nil, err)
	}
	u.mu.Lock()
	u.err = ""
	u.mu.Unlock()
	u.app.hub.SetUpdateNote("")
	return nil
}

// loop checks once a day while automatic updates are on, and installs a
// newer version when it finds one.
func (u *updater) loop(firstDelay time.Duration) {
	time.Sleep(firstDelay)
	for {
		u.maybeRun()
		time.Sleep(10 * time.Minute)
	}
}

func (u *updater) maybeRun() {
	if !u.app.hub.Config().Prefs.AutoUpdate {
		return
	}
	if _, reason := u.check(); reason != "" {
		return
	}
	// Installing restarts the app, which would lose anything being typed in
	// Settings, so a found version waits until the page has been closed.
	const settingsQuiet = 10 * time.Minute
	u.mu.Lock()
	pending := u.pending
	lastTry := u.lastTry
	u.mu.Unlock()
	if pending != "" {
		if !u.app.web.inUse(settingsQuiet) {
			u.mu.Lock()
			u.pending = ""
			u.mu.Unlock()
			logf("installing version %s now that Settings is closed", pending)
			_ = u.Install()
		}
		return
	}
	st := u.app.hub.UpdateState()
	now := time.Now()
	if now.Sub(st.LastUpdateCheck) < updateEvery || now.Sub(lastTry) < updateRetry {
		return
	}
	if err := u.Check(); err != nil {
		return
	}
	v := u.Available()
	if v == "" {
		return
	}
	if u.app.web.inUse(settingsQuiet) {
		logf("version %s is available; it will be installed once Settings is closed", v)
		u.mu.Lock()
		u.pending = v
		u.mu.Unlock()
		return
	}
	logf("version %s is available; installing it automatically", v)
	_ = u.Install()
}

// noteUpdated runs at start: if the version changed since the last run, it
// records that and tells the person with a notification.
func (a *App) noteUpdated() {
	from := a.hub.RecordVersion(version)
	if from == "" || !newerVersion(version, from) {
		return
	}
	logf("updated from %s to %s", from, version)
	if n, ok := a.notifier.(*dbusNotifier); ok && n != nil {
		n.Note(fmt.Sprintf("Libre Mail Tray was updated from version %s to %s. Settings lists what changed.", from, version))
	}
}
