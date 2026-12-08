package main

import (
	"os"
	"testing"
	"time"
)

// Runs only on request (LIBRE_MAIL_TRAY_X11_TEST=1) on a desktop: opens
// xclock as a stand-in mail program, closes it politely through the window
// manager, and checks that it is gone.
func TestToggleWithStandInProgram(t *testing.T) {
	if os.Getenv("LIBRE_MAIL_TRAY_X11_TEST") != "1" {
		t.Skip("set LIBRE_MAIL_TRAY_X11_TEST=1 to try opening and closing a window")
	}
	m, err := mailAppFromEntry("xclock.desktop", map[string]string{"Name": "XClock", "Exec": "/usr/bin/xclock %u"})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Running()) != 0 {
		t.Skip("xclock is already running")
	}
	if err := m.Start(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "xclock running", func() bool { return len(m.Running()) == 1 })
	time.Sleep(time.Second) // let the window appear
	n, err := x11RaiseWindow(m.Running(), m.WMClasses)
	if err != nil || n != 1 {
		t.Fatalf("raise found %d windows, %v", n, err)
	}
	// Minimize, then restore, the way the "minimize" click choice does.
	if err := m.MinimizeOrRestore(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "xclock minimized", func() bool { ok, _ := x11AllMinimized(m.Running(), m.WMClasses); return ok })
	if err := m.MinimizeOrRestore(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "xclock restored", func() bool { ok, _ := x11AllMinimized(m.Running(), m.WMClasses); return !ok })
	if len(m.Running()) != 1 {
		t.Fatal("restoring started a second xclock")
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if len(m.Running()) != 0 {
		t.Fatal("xclock still running")
	}
}
