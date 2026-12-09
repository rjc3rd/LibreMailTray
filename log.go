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

const logKeep = 300

var (
	logMu      sync.Mutex
	logFile    *os.File
	logPath    string
	logWritten int // lines written since the file was last trimmed
)

func openLog() {
	logMu.Lock()
	defer logMu.Unlock()
	logPath = filepath.Join(stateDir(), "libre-mail-tray.log")
	_ = os.MkdirAll(filepath.Dir(logPath), 0o700)
	trimLogLocked()
}

// trimLogLocked keeps the last logKeep lines and reopens the file for adding.
func trimLogLocked() {
	if logFile != nil {
		logFile.Close()
		logFile = nil
	}
	if data, err := os.ReadFile(logPath); err == nil {
		lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(lines) > logKeep {
			_ = writeFileAtomic(logPath, []byte(strings.Join(lines[len(lines)-logKeep:], "\n")+"\n"), 0o600)
		}
	}
	logWritten = 0
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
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
		// A long run with a server that stays down adds a line per retry;
		// trim now and then so the file never grows past twice the limit.
		if logWritten++; logWritten >= logKeep {
			trimLogLocked()
		}
	}
}
