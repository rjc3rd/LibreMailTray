package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"0.4.0", "0.3.1", true}, {"0.3.10", "0.3.9", true}, {"1.0.0", "0.99.99", true},
		{"0.3.1", "0.3.1", false}, {"0.3.0", "0.3.1", false}, {"v0.4.0", "0.3.1", true},
		{"0.4", "0.3.1", false}, {"x.y.z", "0.3.1", false}, {"0.4.0-rc1", "0.3.1", false},
	} {
		if got := newerVersion(c.a, c.b); got != c.want {
			t.Errorf("newerVersion(%q, %q) = %v", c.a, c.b, got)
		}
	}
}

func TestNewestTag(t *testing.T) {
	out := "aaa\trefs/tags/v0.3.1\nbbb\trefs/tags/v0.10.0\nccc\trefs/tags/v0.9.9\nddd\trefs/tags/archive/v9.0.0\neee\trefs/tags/v2.0.0-beta\nfff\trefs/heads/main\n"
	if got := newestTag([]byte(out)); got != "0.10.0" {
		t.Fatalf("newestTag = %q, want 0.10.0", got)
	}
	if got := newestTag(nil); got != "" {
		t.Fatalf("newestTag(nothing) = %q", got)
	}
}

func TestChangesSince(t *testing.T) {
	dir := t.TempDir()
	md := "# Changes\n\n## 9.9.9 (future)\n\n- Not yet.\n\n## " + version + " (today)\n\nIntro line\ncontinued.\n\n- First item\n  wrapped.\n- Second item.\n\n## 0.0.2 (old)\n\n- Old.\n\n## 0.0.1\n\n- Older.\n"
	if err := os.WriteFile(filepath.Join(dir, "CHANGES.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	got := changesSince(dir, "0.0.1")
	if len(got) != 2 || got[0].Version != version || got[1].Version != "0.0.2" {
		t.Fatalf("changesSince = %+v", got)
	}
	want := []string{"Intro line continued.", "First item wrapped.", "Second item."}
	if strings.Join(got[0].Items, "|") != strings.Join(want, "|") {
		t.Fatalf("items = %q", got[0].Items)
	}
	if changesSince(t.TempDir(), "0.0.1") != nil {
		t.Fatal("a missing CHANGES.md should give nothing")
	}
}

func TestRecordVersion(t *testing.T) {
	h := newHub(defaultConfig(), "", "", &State{Baselines: map[string]map[string]Baseline{}}, t.TempDir()+"/state.json")
	if from := h.RecordVersion("0.3.1"); from != "" {
		t.Fatalf("first start reported an update from %q", from)
	}
	if from := h.RecordVersion("0.4.0"); from != "0.3.1" || h.UpdateState().UpdatedFrom != "0.3.1" {
		t.Fatalf("update not recorded: %q %+v", from, h.UpdateState())
	}
	if from := h.RecordVersion("0.4.0"); from != "" {
		t.Fatal("the same version again reported an update")
	}
	h.RecordVersion("0.3.9") // going back is not an update
	if h.UpdateState().UpdatedFrom != "" {
		t.Fatal("going back to an older version was recorded as an update")
	}
}

// gitRun runs git for the test and fails it on errors.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.net",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.net", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// fakeRelease writes a project folder whose build script makes a stand-in
// program that reports the given version.
func fakeRelease(t *testing.T, dir, v string) {
	t.Helper()
	_ = os.MkdirAll(filepath.Join(dir, "packaging"), 0o755)
	build := "#!/bin/sh\nset -eu\ncd \"$(dirname \"$0\")/..\"\nmkdir -p dist\nprintf '#!/bin/sh\\necho Libre Mail Tray " + v + "\\n' > dist/libre-mail-tray\nchmod +x dist/libre-mail-tray\n"
	_ = os.WriteFile(filepath.Join(dir, "packaging", "build.sh"), []byte(build), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "packaging", "install-home.sh"), []byte("#!/bin/sh\necho installed\n"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "CHANGES.md"), []byte("# Changes\n\n## "+v+"\n\n- Release "+v+".\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("dist/\n"), 0o644)
}

// The whole update path with real git: a "GitHub" (a bare repository), a
// person's clone at the running version, and a newer tag published later.
func TestUpdateWithGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	if findGo() == "" {
		t.Skip("go is not installed")
	}
	root := t.TempDir()
	origin := filepath.Join(root, "origin.git")
	work := filepath.Join(root, "maintainer")
	clone := filepath.Join(root, "LibreMailTray")
	gitRun(t, root, "init", "-q", "--bare", "-b", "main", origin)
	gitRun(t, root, "init", "-q", "-b", "main", work)
	fakeRelease(t, work, version)
	gitRun(t, work, "add", "-A")
	gitRun(t, work, "commit", "-q", "-m", "current")
	gitRun(t, work, "tag", "v"+version)
	gitRun(t, work, "remote", "add", "origin", origin)
	gitRun(t, work, "push", "-q", "origin", "main", "--tags")
	gitRun(t, root, "clone", "-q", origin, clone)

	h := newHub(defaultConfig(), "", "", &State{Baselines: map[string]map[string]Baseline{}}, filepath.Join(root, "state.json"))
	app := &App{hub: h}
	u := newUpdater(app)
	u.sourceDir = clone
	var detached []string
	u.startDetach = func(dir string, env []string, logPath string, name string, args ...string) error {
		detached = append(detached, dir, strings.Join(append([]string{name}, args...), " "))
		return nil
	}
	t.Setenv("LIBRE_MAIL_TRAY_STATE", root)

	// Nothing newer yet.
	if err := u.Check(); err != nil {
		t.Fatal(err)
	}
	if v := u.View(); v.Available || v.Latest != version || v.Origin != origin || h.UpdateState().LastUpdateCheck.IsZero() {
		t.Fatalf("before the release: %+v", v)
	}
	if err := u.Install(); err == nil {
		t.Fatal("Install with nothing newer should refuse")
	}

	// The maintainer publishes a newer version.
	next := "99.0.0"
	fakeRelease(t, work, next)
	gitRun(t, work, "commit", "-q", "-am", "next")
	gitRun(t, work, "tag", "v"+next)
	gitRun(t, work, "push", "-q", "origin", "main", "--tags")

	// A change made by hand in the person's folder blocks the update.
	os.WriteFile(filepath.Join(clone, "CHANGES.md"), []byte("mine"), 0o644)
	if err := u.Check(); err != nil {
		t.Fatal(err)
	}
	if v := u.View(); !v.Available || v.Latest != next {
		t.Fatalf("after the release: %+v", v)
	}
	if err := u.Install(); err == nil || !strings.Contains(err.Error(), "changed by hand") {
		t.Fatalf("hand-changed folder: %v", err)
	}
	if !strings.Contains(h.summaryLocked().Tooltip, "could not be installed") {
		t.Fatal("a failed update should be mentioned in the tray")
	}
	gitRun(t, clone, "checkout", "-q", "--", "CHANGES.md")

	if err := u.Install(); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(gitRun(t, clone, "describe", "--tags")); got != "v"+next {
		t.Fatalf("folder is at %s, want v%s", got, next)
	}
	if branch := strings.TrimSpace(gitRun(t, clone, "rev-parse", "--abbrev-ref", "HEAD")); branch != "main" {
		t.Fatalf("folder left on %q, want main", branch)
	}
	if len(detached) != 2 || detached[0] != clone || detached[1] != "sh packaging/install-home.sh" {
		t.Fatalf("install script start = %q", detached)
	}
	if v := u.View(); !v.Restarting || v.Busy == "" {
		t.Fatalf("while restarting: %+v", v)
	}
	if strings.Contains(h.summaryLocked().Tooltip, "could not be installed") {
		t.Fatal("the failure note should be gone after a good update")
	}
}

// Without a reachable server the check fails in plain words, and nothing changes.
func TestUpdateCheckOffline(t *testing.T) {
	h := newHub(defaultConfig(), "", "", &State{Baselines: map[string]map[string]Baseline{}}, t.TempDir()+"/state.json")
	u := newUpdater(&App{hub: h})
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "packaging"), 0o755)
	os.WriteFile(filepath.Join(dir, "packaging", "install-home.sh"), nil, 0o755)
	os.Mkdir(filepath.Join(dir, ".git"), 0o755)
	u.sourceDir = dir
	u.run = func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
		return []byte("fatal: unable to access 'https://example.net/x.git/': Could not resolve host: example.net"), &exec.ExitError{}
	}
	err := u.Check()
	if err == nil || !strings.Contains(err.Error(), "could not be reached") {
		t.Fatalf("offline check: %v", err)
	}
	if !h.UpdateState().LastUpdateCheck.IsZero() {
		t.Fatal("a failed check must not count as the day's check")
	}
}

func TestUpdateNotPossibleWithoutFolder(t *testing.T) {
	h := newHub(defaultConfig(), "", "", &State{Baselines: map[string]map[string]Baseline{}}, t.TempDir()+"/state.json")
	u := newUpdater(&App{hub: h})
	u.sourceDir = filepath.Join(t.TempDir(), "gone")
	v := u.View()
	if v.Possible || !strings.Contains(v.Reason, "no longer exists") {
		t.Fatalf("missing folder: %+v", v)
	}
	// The daily loop does nothing (and does not crash) in that case.
	u.maybeRun()
	_ = time.Now()
}

// With automatic updates off, a lasting account problem suggests checking.
func TestTooltipMentionsUpdatesWhenOff(t *testing.T) {
	cfg := defaultConfig()
	cfg.Prefs.AutoUpdate = false
	cfg.Accounts = []Account{{ID: "a1", Host: "imap.example.com", Username: "me", Enabled: true, Folders: []string{"INBOX"}}}
	cfg.normalize()
	h := newHub(cfg, "", "", &State{Baselines: map[string]map[string]Baseline{}}, t.TempDir()+"/state.json")
	h.accts["a1"] = &acctState{status: "problem", folders: map[string]*FolderInfo{},
		problem: explain(atStage(stageLogin, os.ErrPermission), &cfg.Accounts[0]), problemSince: time.Now()}
	if tip := h.summaryLocked().Tooltip; !strings.Contains(tip, "Automatic updates are turned off") {
		t.Fatalf("tooltip = %q", tip)
	}
	h.state.LatestSeen = "99.0.0"
	if tip := h.summaryLocked().Tooltip; !strings.Contains(tip, "Version 99.0.0 is available") {
		t.Fatalf("tooltip = %q", tip)
	}
	h.cfg.Prefs.AutoUpdate = true
	if tip := h.summaryLocked().Tooltip; strings.Contains(tip, "update") || strings.Contains(tip, "Update") {
		t.Fatalf("with automatic updates on, no hint expected: %q", tip)
	}
}

// An automatic install waits while Settings is open, then goes ahead.
func TestAutoInstallWaitsForSettings(t *testing.T) {
	h := newHub(defaultConfig(), "", "", &State{Baselines: map[string]map[string]Baseline{}}, t.TempDir()+"/state.json")
	app := &App{hub: h, web: &webUI{}}
	u := newUpdater(app)
	app.updates = u
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "packaging"), 0o755)
	os.WriteFile(filepath.Join(dir, "packaging", "install-home.sh"), nil, 0o755)
	os.Mkdir(filepath.Join(dir, ".git"), 0o755)
	u.sourceDir = dir
	var calls []string
	u.run = func(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
		calls = append(calls, strings.Join(args, " "))
		if len(args) > 0 && args[0] == "ls-remote" {
			return []byte("abc\trefs/tags/v99.0.0\n"), nil
		}
		return nil, &exec.ExitError{} // stop the install at its first step
	}
	installs := func() int {
		n := 0
		for _, c := range calls {
			if strings.HasPrefix(c, "status") {
				n++
			}
		}
		return n
	}
	app.web.lastUsed.Store(time.Now().Unix()) // Settings is open
	u.maybeRun()
	if installs() != 0 || u.pending != "99.0.0" {
		t.Fatalf("installed while Settings was open (pending %q, calls %q)", u.pending, calls)
	}
	u.maybeRun()
	if installs() != 0 {
		t.Fatal("installed while Settings was still open")
	}
	app.web.lastUsed.Store(time.Now().Add(-11 * time.Minute).Unix()) // closed a while ago
	checks := len(calls)
	u.maybeRun()
	if installs() != 1 || u.pending != "" {
		t.Fatalf("did not install after Settings closed (calls %q)", calls)
	}
	if strings.HasPrefix(calls[checks], "ls-remote") {
		t.Fatal("a waiting version should be installed without asking the server again")
	}
}
