package main

import (
	"sync"

	"fyne.io/systray"
)

// tray owns the icon and its right-click menu.
type tray struct {
	app *App

	mu        sync.Mutex
	last      Summary
	haveLast  bool
	lastColor badgeColors
	lines     []*systray.MenuItem
	mApp      *systray.MenuItem
	mClear    *systray.MenuItem
	appName   string
	appOpen   bool
	appMode   string
}

func newTray(app *App) *tray { return &tray{app: app} }

// colorChanged redraws the icon after the desktop's badge color changed.
func (t *tray) colorChanged() {
	t.mu.Lock()
	s, ok := t.last, t.haveLast
	t.mu.Unlock()
	if ok {
		t.Update(s)
	}
}

// setup runs once systray is ready; it builds the menu.
func (t *tray) setup() {
	systray.SetTitle("Libre Mail Tray")
	systray.SetIcon(iconPNG(64, iconNoAccounts, 0, false, false, currentCountColor()))
	systray.SetTooltip("Libre Mail Tray")

	// Up to 12 account lines; unused ones stay hidden.
	for i := 0; i < 12; i++ {
		m := systray.AddMenuItem("", "")
		m.Disable()
		m.Hide()
		t.lines = append(t.lines, m)
	}
	systray.AddSeparator()
	t.mApp = systray.AddMenuItem("Open mail program", "")
	t.mClear = systray.AddMenuItem("Clear the count", "Start counting new mail from now")
	mCheck := systray.AddMenuItem("Check for mail now", "")
	systray.AddSeparator()
	mFolders := systray.AddMenuItem("Choose folders…", "")
	mSettings := systray.AddMenuItem("Settings…", "")
	systray.AddSeparator()
	mQuit := systray.AddMenuItem("Quit Libre Mail Tray", "")

	go func() {
		for {
			select {
			case <-t.mApp.ClickedCh:
				go t.app.ToggleMailApp(false)
			case <-t.mClear.ClickedCh:
				t.app.hub.Click()
			case <-mCheck.ClickedCh:
				t.app.hub.CheckNow()
			case <-mFolders.ClickedCh:
				t.app.OpenSettings("folders")
			case <-mSettings.ClickedCh:
				t.app.OpenSettings("")
			case <-mQuit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
	t.mu.Lock()
	if t.haveLast {
		s := t.last
		t.mu.Unlock()
		t.Update(s)
		return
	}
	t.mu.Unlock()
}

// Update shows a new summary: icon, tooltip and the account lines.
func (t *tray) Update(s Summary) {
	t.mu.Lock()
	cc := currentCountColor()
	changedIcon := !t.haveLast || t.last.Count != s.Count || t.last.Warning != s.Warning || t.last.Stopped != s.Stopped ||
		t.last.NoAccounts != s.NoAccounts || t.lastColor != cc
	t.last, t.haveLast, t.lastColor = s, true, cc
	lines := t.lines
	t.mu.Unlock()
	if lines == nil {
		return // not set up yet; setup shows it
	}
	if changedIcon {
		kind := iconNormal
		if s.NoAccounts {
			kind = iconNoAccounts
		}
		systray.SetIcon(iconPNG(64, kind, s.Count, s.Warning, s.Stopped, cc))
	}
	systray.SetTooltip("Libre Mail Tray\n" + s.Tooltip)
	for i, m := range lines {
		if i < len(s.Lines) {
			m.SetTitle(s.Lines[i])
			m.Show()
		} else {
			m.Hide()
		}
	}
	if s.Mode == BadgeSinceClick && s.Count > 0 {
		t.mClear.Show()
	} else {
		t.mClear.Hide()
	}
}

// setMailApp updates the menu item that opens or closes the mail program.
func (t *tray) setMailApp(name string, open bool) {
	mode := t.app.hub.Config().Prefs.ClickWhenOpen
	t.mu.Lock()
	if t.mApp == nil || (t.appName == name && t.appOpen == open && t.appMode == mode) {
		t.mu.Unlock()
		return
	}
	t.appName, t.appOpen, t.appMode = name, open, mode
	m := t.mApp
	t.mu.Unlock()
	if name == "" {
		m.SetTitle("Choose a mail program…")
		return
	}
	if open {
		switch mode {
		case ClickFront:
			m.SetTitle("Show " + name)
		case ClickMinimize:
			m.SetTitle("Minimize or restore " + name)
		default:
			m.SetTitle("Close " + name)
		}
	} else {
		m.SetTitle("Open " + name)
	}
}
