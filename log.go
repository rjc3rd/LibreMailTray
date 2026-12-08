package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// The log keeps the last 300 lines in the state folder. It never contains
// passwords, senders or subjects: only account IDs, server names and errors.

var (
	logMu   sync.Mutex
	logFile *os.File
)

func openLog() {
	path := filepath.Join(stateDir(), "libre-mail-tray.log")
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	if data, err := os.ReadFile(path); err == nil {
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) > 300 {
			_ = writeFileAtomic(path, []byte(strings.Join(lines[len(lines)-300:], "\n")+"\n"), 0o600)
		}
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		logFile = f
	}
}

func logf(format string, args ...any) {
	line := time.Now().Format("2006-01-02 15:04:05") + " " + fmt.Sprintf(format, args...)
	logMu.Lock()
	defer logMu.Unlock()
	fmt.Fprintln(os.Stderr, line)
	if logFile != nil {
		fmt.Fprintln(logFile, line)
	}
}
