package main

import (
	"bufio"
	"flag"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"fyne.io/systray"
)

const version = "0.4.1"

// App ties the pieces together.
type App struct {
	hub      *Hub
	tray     *tray
	web      *webUI
	notifier Notifier
	finder   *discoverer // settings lookup; nil = the real one
	updates  *updater

	toggleMu   sync.Mutex
	lastToggle time.Time
	busy       bool
}

func main() {
	background := flag.Bool("background", false, "start without opening Settings (used at login)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	writeIcon := flag.String("write-icon", "", "write the application icon as a PNG file and exit")
	iconSize := flag.Int("icon-size", 128, "size of the icon written by --write-icon")
	flag.Parse()

	if *showVersion {
		fmt.Println("Libre Mail Tray", version)
		return
	}
	if *writeIcon != "" {
		if err := os.WriteFile(*writeIcon, appIconPNG(*iconSize), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}

	// One copy at a time: a second start opens Settings in the running one.
	sock := filepath.Join(runtimeDir(), "libre-mail-tray.sock")
	if c, err := net.Dial("unix", sock); err == nil {
		if !*background {
			fmt.Fprintln(c, "settings")
		}
		c.Close()
		return
	}
	_ = os.Remove(sock)
	ln, err := net.Listen("unix", sock)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Libre Mail Tray could not start: %v\n", err)
		os.Exit(1)
	}
	defer os.Remove(sock)

	if os.Getenv("LIBRE_MAIL_TRAY_DEV_SECRETS") == "memory" {
		// Development: keep passwords in memory instead of the password store.
		memSecrets = map[string]string{}
	}
	openLog()
	logf("Libre Mail Tray %s starting", version)
	cfg, warning := loadConfig(configPath())
	if warning != "" {
		logf("%s", warning)
	}
	st := loadState(statePath())
	app := &App{hub: newHub(cfg, configPath(), warning, st, statePath())}
	app.tray = newTray(app)

	icon := writeNotificationIcon()
	n, err := newNotifier(icon, func() { app.OpenMailApp() })
	if err != nil {
		logf("notifications are not available: %v", err)
		n = nil
	} else {
		app.notifier = n
	}
	if n != nil {
		app.hub.setUI(app.tray, n)
	} else {
		app.hub.setUI(app.tray, nil)
	}

	app.updates = newUpdater(app)
	app.noteUpdated()

	app.web, err = startWeb(app)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Libre Mail Tray could not start its Settings page: %v\n", err)
		os.Exit(1)
	}

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
				line, _ := bufio.NewReader(c).ReadString('\n')
				if strings.TrimSpace(line) == "settings" {
					app.OpenSettings("")
				}
			}(c)
		}
	}()

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		<-sigs
		systray.Quit()
	}()

	// A left click toggles the mail program; the menu opens with a right click.
	systray.SetOnTapped(func() { go app.ToggleMailApp(true) })

	systray.Run(func() {
		// The mail count takes the desktop's badge color, and follows it
		// when the theme changes.
		watchCountColor(app.tray.colorChanged)
		app.tray.setup()
		app.hub.Start()
		go app.watchMailApp()
		go app.watchSleep()
		// The first update check waits a few minutes, so a start at login
		// does not compete with everything else that starts then.
		delay := 3 * time.Minute
		if d, err := time.ParseDuration(os.Getenv("LIBRE_MAIL_TRAY_UPDATE_DELAY")); err == nil {
			delay = d // development and tests
		}
		go app.updates.loop(delay)
		if len(cfg.Accounts) == 0 || warning != "" {
			app.OpenSettings("")
		}
	}, func() {
		logf("stopping")
		app.hub.Stop()
		if app.notifier != nil {
			app.notifier.Close()
		}
	})
	ln.Close()
}

func runtimeDir() string {
	if d := os.Getenv("XDG_RUNTIME_DIR"); d != "" {
		return d
	}
	return os.TempDir()
}

// writeNotificationIcon keeps a copy of the icon where the notification
// service can read it. It is written only when missing.
func writeNotificationIcon() string {
	home := os.Getenv("XDG_DATA_HOME")
	if home == "" {
		home = filepath.Join(os.Getenv("HOME"), ".local", "share")
	}
	installed := filepath.Join(home, "icons", "hicolor", "128x128", "apps", "libre-mail-tray.png")
	if _, err := os.Stat(installed); err == nil {
		return installed
	}
	for _, p := range []string{"/usr/share/icons/hicolor/128x128/apps/libre-mail-tray.png"} {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	path := filepath.Join(stateDir(), "icon.png")
	if _, err := os.Stat(path); err != nil {
		_ = writeFileAtomic(path, appIconPNG(128), 0o644)
	}
	return path
}

// OpenSettings opens the Settings page in the default browser.
func (a *App) OpenSettings(section string) {
	url := a.web.url(section)
	if os.Getenv("LIBRE_MAIL_TRAY_PRINT_URL") == "1" {
		// Development: print the link instead of opening the browser.
		fmt.Println("SETTINGS", url)
		return
	}
	cmd := exec.Command("xdg-open", url)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		logf("could not open the browser: %v", err)
		return
	}
	go cmd.Wait()
}

func (a *App) mailApp() (*MailApp, error) {
	return findMailApp(a.hub.Config().Prefs.MailApp)
}

// ToggleMailApp runs when the icon (or the menu item) is clicked: open the
// mail program if it is closed; otherwise close it or bring it to the front.
func (a *App) ToggleMailApp(fromIcon bool) {
	a.toggleMu.Lock()
	if a.busy || time.Since(a.lastToggle) < 1500*time.Millisecond {
		a.toggleMu.Unlock()
		return // a double click, or still closing
	}
	a.busy = true
	a.lastToggle = time.Now()
	a.toggleMu.Unlock()
	defer func() {
		a.toggleMu.Lock()
		a.busy = false
		a.lastToggle = time.Now()
		a.toggleMu.Unlock()
		a.updateMailAppItem()
	}()

	a.hub.Click()
	m, err := a.mailApp()
	if err != nil {
		a.problemNote(err.Error())
		a.OpenSettings("mailapp")
		return
	}
	if len(m.Running()) == 0 {
		if err := m.Start(); err != nil {
			a.problemNote(err.Error())
		}
		return
	}
	switch a.hub.Config().Prefs.ClickWhenOpen {
	case ClickFront:
		if err := m.Raise(); err != nil {
			a.problemNote(err.Error())
		}
		return
	case ClickMinimize:
		if err := m.MinimizeOrRestore(); err != nil {
			a.problemNote(err.Error())
		}
		return
	}
	if err := m.Close(); err != nil {
		a.problemNote(err.Error())
	}
}

// OpenMailApp runs when the notification is clicked: it only ever opens.
func (a *App) OpenMailApp() {
	a.hub.Click()
	m, err := a.mailApp()
	if err != nil {
		a.problemNote(err.Error())
		return
	}
	if len(m.Running()) == 0 {
		if err := m.Start(); err != nil {
			a.problemNote(err.Error())
		}
	} else {
		_ = m.Raise()
	}
	a.updateMailAppItem()
}

// problemNote shows a short notification for a problem with the mail program.
func (a *App) problemNote(msg string) {
	logf("mail program: %s", msg)
	if n, ok := a.notifier.(*dbusNotifier); ok && n != nil {
		n.Note(msg)
	}
}

func (a *App) updateMailAppItem() {
	m, err := a.mailApp()
	if err != nil {
		a.tray.setMailApp("", false)
		return
	}
	a.tray.setMailApp(m.Name, len(m.Running()) > 0)
}

// watchMailApp keeps the menu item's wording ("Open" or "Close") current.
func (a *App) watchMailApp() {
	for {
		a.updateMailAppItem()
		time.Sleep(3 * time.Second)
	}
}

// watchSleep notices when the laptop wakes from sleep (the wall clock jumps
// ahead) and reconnects every account, because connections rarely survive.
func (a *App) watchSleep() {
	last := time.Now().Round(0)
	for {
		time.Sleep(20 * time.Second)
		now := time.Now().Round(0)
		if now.Sub(last) > 60*time.Second {
			logf("woke from sleep; reconnecting")
			a.hub.Reconnect()
		}
		last = now
	}
}
