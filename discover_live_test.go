package main

import (
	"context"
	"os"
	"testing"
	"time"
)

// Opt-in (LIBRE_MAIL_TRAY_DISCOVER_TEST=1): looks up real providers' settings
// over the internet. Read-only; no login is tried.
func TestDiscoverLive(t *testing.T) {
	if os.Getenv("LIBRE_MAIL_TRAY_DISCOVER_TEST") != "1" {
		t.Skip("set LIBRE_MAIL_TRAY_DISCOVER_TEST=1 to look up real providers")
	}
	for _, email := range []string{"someone@librehost.dev", "someone@riseup.net", "someone@gmail.com", "someone@fastmail.com", "someone@posteo.de", "someone@no-such-domain-libre-mail-tray.example"} {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		start := time.Now()
		f, err := newDiscoverer().discover(ctx, email)
		cancel()
		if f == nil {
			t.Logf("%-50s nothing found (%v) in %v", email, err, time.Since(start).Round(time.Millisecond))
			continue
		}
		t.Logf("%-50s %s:%d %s user %s, from %s %s, in %v", email, f.Host, f.Port, f.Security, f.Username, f.Source, f.Where, time.Since(start).Round(time.Millisecond))
	}
}
