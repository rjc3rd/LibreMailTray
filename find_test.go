package main

import (
	"os"
	"testing"
)

// Read-only (LIBRE_MAIL_TRAY_FIND_TEST=1): finds the default mail program,
// its processes and its windows, and changes nothing.
func TestFindDefaultMailApp(t *testing.T) {
	if os.Getenv("LIBRE_MAIL_TRAY_FIND_TEST") != "1" {
		t.Skip()
	}
	m, err := findMailApp("")
	if err != nil {
		t.Fatal(err)
	}
	pids := m.Running()
	x, err := openX11()
	if err != nil {
		t.Fatal(err)
	}
	defer x.c.Close()
	ws := x.windowsOf(pids, m.WMClasses)
	t.Logf("%s (%s): argv %q, names %q, %d processes, %d windows; %d mail programs installed",
		m.Name, m.ID, m.Argv, m.ProcNames, len(pids), len(ws), len(listMailApps()))
}
