package main

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// MailApp is a mail program found through its desktop entry (.desktop file),
// the same entry the system menu uses to start it.
type MailApp struct {
	ID        string   `json:"id"`   // desktop file name, e.g. thunderbird.desktop
	Name      string   `json:"name"` // e.g. Thunderbird
	Argv      []string `json:"-"`
	ProcNames []string `json:"-"` // process names to look for
	WMClasses []string `json:"-"` // window classes to look for (lower case)
}

func applicationDirs() []string {
	var dirs []string
	home := os.Getenv("XDG_DATA_HOME")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".local", "share")
	}
	dirs = append(dirs, filepath.Join(home, "applications"))
	data := os.Getenv("XDG_DATA_DIRS")
	if data == "" {
		data = "/usr/local/share:/usr/share"
	}
	for _, d := range strings.Split(data, ":") {
		if d != "" {
			dirs = append(dirs, filepath.Join(d, "applications"))
		}
	}
	return dirs
}

// desktopEntry reads the [Desktop Entry] group of a .desktop file.
func desktopEntry(path string) (map[string]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]string{}
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "[") {
			in = line == "[Desktop Entry]"
			continue
		}
		if !in {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if _, dup := out[k]; !dup {
			out[k] = strings.TrimSpace(v)
		}
	}
	return out, sc.Err()
}

// splitExec splits an Exec line into arguments and drops the field codes
// (%u, %f and so on), following the desktop entry specification.
func splitExec(s string) []string {
	var args []string
	var cur strings.Builder
	inQuote, have := false, false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case inQuote && c == '\\' && i+1 < len(s):
			i++
			cur.WriteByte(s[i])
		case c == '"':
			inQuote = !inQuote
			have = true
		case !inQuote && (c == ' ' || c == '\t'):
			if have {
				args = append(args, cur.String())
				cur.Reset()
				have = false
			}
		default:
			cur.WriteByte(c)
			have = true
		}
	}
	if have {
		args = append(args, cur.String())
	}
	var out []string
	for _, a := range args {
		if len(a) == 2 && a[0] == '%' {
			if a[1] == '%' {
				out = append(out, "%")
			}
			continue
		}
		out = append(out, strings.ReplaceAll(a, "%%", "%"))
	}
	return out
}

func loadMailApp(id string) (*MailApp, error) {
	for _, dir := range applicationDirs() {
		path := filepath.Join(dir, id)
		e, err := desktopEntry(path)
		if err != nil {
			continue
		}
		return mailAppFromEntry(id, e)
	}
	return nil, fmt.Errorf("the menu entry %s was not found", id)
}

func mailAppFromEntry(id string, e map[string]string) (*MailApp, error) {
	argv := splitExec(e["Exec"])
	if len(argv) == 0 {
		return nil, fmt.Errorf("the menu entry %s has no command to start", id)
	}
	m := &MailApp{ID: id, Name: e["Name"], Argv: argv}
	if m.Name == "" {
		m.Name = strings.TrimSuffix(id, ".desktop")
	}
	names := map[string]bool{}
	add := func(n string) {
		n = strings.ToLower(strings.TrimSpace(n))
		if n != "" && n != "env" && n != "sh" && n != "bash" && n != "flatpak" && n != "snap" {
			names[n] = true
		}
	}
	// The program itself, skipping "env VAR=x" and "flatpak run" wrappers.
	i := 0
	if filepath.Base(argv[0]) == "env" {
		for i = 1; i < len(argv) && strings.Contains(argv[i], "="); i++ {
		}
	}
	if i < len(argv) {
		base := filepath.Base(argv[i])
		if base == "flatpak" {
			for _, a := range argv[i+1:] {
				if strings.HasPrefix(a, "--command=") {
					add(filepath.Base(strings.TrimPrefix(a, "--command=")))
				} else if !strings.HasPrefix(a, "-") && a != "run" && strings.Count(a, ".") >= 2 {
					parts := strings.Split(a, ".")
					add(parts[len(parts)-1])
					m.WMClasses = append(m.WMClasses, strings.ToLower(a))
				}
			}
		} else {
			add(base)
		}
	}
	add(strings.TrimSuffix(id, ".desktop"))
	if wm := strings.ToLower(e["StartupWMClass"]); wm != "" {
		m.WMClasses = append(m.WMClasses, wm)
		// "thunderbird-default" → "thunderbird"
		if head, _, ok := strings.Cut(wm, "-"); ok {
			add(head)
		} else {
			add(wm)
		}
	}
	for n := range names {
		m.ProcNames = append(m.ProcNames, n)
		m.WMClasses = append(m.WMClasses, n)
	}
	sort.Strings(m.ProcNames)
	return m, nil
}

// defaultMailAppID asks the system which program handles mailto: links.
func defaultMailAppID() string {
	out, err := exec.Command("xdg-mime", "query", "default", "x-scheme-handler/mailto").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// findMailApp returns the chosen mail program, or the system default.
func findMailApp(pref string) (*MailApp, error) {
	id := pref
	if id == "" {
		id = defaultMailAppID()
	}
	if id == "" {
		return nil, errors.New("No default mail program is set on this computer. Choose one in Settings.")
	}
	m, err := loadMailApp(id)
	if err != nil {
		return nil, fmt.Errorf("The mail program could not be found (%v). Choose one in Settings.", err)
	}
	return m, nil
}

// listMailApps finds installed programs that can handle mail.
func listMailApps() []MailApp {
	def := defaultMailAppID()
	seen := map[string]bool{}
	var out []MailApp
	for _, dir := range applicationDirs() {
		entries, _ := os.ReadDir(dir)
		for _, de := range entries {
			id := de.Name()
			if !strings.HasSuffix(id, ".desktop") || seen[id] || id == "libre-mail-tray.desktop" {
				continue
			}
			seen[id] = true
			e, err := desktopEntry(filepath.Join(dir, id))
			if err != nil || e["Type"] != "Application" || e["NoDisplay"] == "true" || e["Hidden"] == "true" {
				continue
			}
			// Browsers also register for email links (for webmail), so only
			// programs in the Email category count, plus the system default.
			mail := id == def
			for _, c := range strings.Split(e["Categories"], ";") {
				if c == "Email" {
					mail = true
				}
			}
			if !mail {
				continue
			}
			if m, err := mailAppFromEntry(id, e); err == nil {
				out = append(out, *m)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name) })
	return out
}

// Running returns the process IDs of this mail program that belong to the
// current user.
func (m *MailApp) Running() []int {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	uid := uint32(os.Getuid())
	self := os.Getpid()
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		info, err := os.Stat("/proc/" + e.Name())
		if err != nil {
			continue
		}
		if st, ok := info.Sys().(*syscall.Stat_t); !ok || st.Uid != uid {
			continue
		}
		comm, err := os.ReadFile("/proc/" + e.Name() + "/comm")
		if err != nil {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(string(comm)))
		if stat, err := os.ReadFile("/proc/" + e.Name() + "/stat"); err == nil {
			// Skip zombies (state Z) and processes that are shutting down (X).
			if i := strings.LastIndexByte(string(stat), ')'); i > 0 && i+2 < len(stat) && (stat[i+2] == 'Z' || stat[i+2] == 'X') {
				continue
			}
		}
		for _, n := range m.ProcNames {
			// The kernel cuts process names at 15 characters.
			if len(n) > 15 {
				n = n[:15]
			}
			if name == n {
				pids = append(pids, pid)
				break
			}
		}
	}
	return pids
}

// Start launches the mail program the way the system menu would, detached
// from this program.
func (m *MailApp) Start() error {
	cmd := exec.Command(m.Argv[0], m.Argv[1:]...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Dir = os.Getenv("HOME")
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("%s could not be started: %v", m.Name, err)
	}
	go cmd.Wait()
	return nil
}

// Close asks the mail program to close the way its own close button would.
// If it has no windows this program can reach (for example on Wayland), it
// is asked to quit with SIGTERM. It is never killed: if a window is waiting
// for an answer (such as "save this draft?"), it stays open.
func (m *MailApp) Close() error {
	pids := m.Running()
	if len(pids) == 0 {
		return nil
	}
	closed, err := x11CloseWindows(pids, m.WMClasses)
	if err != nil {
		logf("x11 close: %v", err)
	}
	if closed == 0 {
		for _, p := range pids {
			_ = syscall.Kill(p, syscall.SIGTERM)
		}
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if len(m.Running()) == 0 {
			return nil
		}
		time.Sleep(300 * time.Millisecond)
	}
	return fmt.Errorf("%s is still open. It may be waiting for an answer in one of its windows, such as whether to save a draft.", m.Name)
}

// MinimizeOrRestore minimizes the mail program's windows, or restores them
// if they are all minimized. If no window can be reached (for example on
// Wayland), starting the program again usually makes it show itself.
func (m *MailApp) MinimizeOrRestore() error {
	_, n, err := x11MinimizeOrRestore(m.Running(), m.WMClasses)
	if err != nil {
		logf("x11 minimize: %v", err)
	}
	if err != nil || n == 0 {
		return m.Start()
	}
	return nil
}

// Raise brings the mail program's main window to the front.
func (m *MailApp) Raise() error {
	n, err := x11RaiseWindow(m.Running(), m.WMClasses)
	if err != nil || n == 0 {
		// Starting it again usually makes a running program show itself.
		return m.Start()
	}
	return nil
}
