package main

import (
	"image/color"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestParseCSSColor(t *testing.T) {
	cases := map[string]color.RGBA{
		"#e54980":              {0xe5, 0x49, 0x80, 0xff},
		"#E54980":              {0xe5, 0x49, 0x80, 0xff},
		"#fff":                 {0xff, 0xff, 0xff, 0xff},
		"#0c75de80":            {0x0c, 0x75, 0xde, 0xff},
		"rgb(12, 117, 222)":    {12, 117, 222, 0xff},
		"rgba(229,73,128,0.5)": {229, 73, 128, 0xff},
		" #242424 ":            {0x24, 0x24, 0x24, 0xff},
	}
	for in, want := range cases {
		if got, ok := parseCSSColor(in); !ok || got != want {
			t.Errorf("%q = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "pink", "#12", "#zzzzzz", "rgb(300,0,0)", "transparent", "linear-gradient(red, blue)"} {
		if _, ok := parseCSSColor(bad); ok {
			t.Errorf("%q should not be read as a color", bad)
		}
	}
}

// The rules as they appear in the owner's Mint-Y-Dark-Pink theme, plus odd
// cases: comments, a selector list, a later rule that wins.
func TestThemeBadgeColors(t *testing.T) {
	css := `
.grouped-window-list-number-label {
  font-size: 0.8em;
  z-index: 99;
  color: #ffffff; }

.grouped-window-list-badge {
  border-radius: 9999px;
  background-color: #e54980;
  margin: 0; }
.grouped-window-list-badge-other { background-color: #00ff00; }
`
	c, ok := themeBadgeColors(css)
	if !ok || c.bg != (color.RGBA{0xe5, 0x49, 0x80, 0xff}) || c.fg != (color.RGBA{0xff, 0xff, 0xff, 0xff}) {
		t.Fatalf("pink theme: %v %v", c, ok)
	}
	css2 := `/* .grouped-window-list-badge { background-color: #111111; } */
.panel, .grouped-window-list-badge { background-color: #0c75de; }
.grouped-window-list-badge { background-color: #c8ac69 !important; }`
	c, ok = themeBadgeColors(css2)
	if !ok || c.bg != (color.RGBA{0xc8, 0xac, 0x69, 0xff}) {
		t.Fatalf("later rule should win: %v %v", c, ok)
	}
	if _, ok := themeBadgeColors(".panel { background-color: #000; }"); ok {
		t.Fatal("a theme without the badge rule has no color")
	}
}

func TestTextOn(t *testing.T) {
	white := color.RGBA{0xff, 0xff, 0xff, 0xff}
	for _, hex := range []string{"#0c75de", "#e54980", "#242424", "#e53935"} {
		c, _ := parseCSSColor(hex)
		if textOn(c) != white {
			t.Errorf("%s should get white numbers", hex)
		}
	}
	for _, hex := range []string{"#f0f0f0", "#ffe680"} {
		c, _ := parseCSSColor(hex)
		if textOn(c) == white {
			t.Errorf("%s is too light for white numbers", hex)
		}
	}
}

func TestCinnamonThemeFile(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))
	t.Setenv("XDG_DATA_DIRS", filepath.Join(home, "sys"))
	mk := func(p string) string {
		p = filepath.Join(home, p, "cinnamon", "cinnamon.css")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(".grouped-window-list-badge { background-color: #e54980; }"), 0o644)
		return p
	}
	sys := mk("sys/themes/Pinky")
	if p, ok := cinnamonThemeFile("Pinky"); !ok || p != sys {
		t.Fatalf("system theme: %q %v", p, ok)
	}
	own := mk(".themes/Pinky") // the person's own copy wins, as in Cinnamon
	if p, ok := cinnamonThemeFile("Pinky"); !ok || p != own {
		t.Fatalf("own theme: %q %v", p, ok)
	}
	for _, bad := range []string{"../etc", "a/b", "..", "Missing"} {
		if _, ok := cinnamonThemeFile(bad); ok {
			t.Errorf("%q should not be found", bad)
		}
	}

	// The whole Cinnamon lookup, with gsettings stood in for.
	old := cinnamonThemeName
	t.Cleanup(func() { cinnamonThemeName = old })
	cinnamonThemeName = func() (string, bool) { return "Pinky", true }
	t.Setenv("XDG_CURRENT_DESKTOP", "X-Cinnamon")
	if c, src := lookupCountColor(); c.bg != (color.RGBA{0xe5, 0x49, 0x80, 0xff}) || src != "Cinnamon theme" {
		t.Fatalf("lookup = %v from %s", c, src)
	}
	// A theme that cannot be found: never an error, only the default.
	cinnamonThemeName = func() (string, bool) { return "Gone", true }
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(home, "no-bus"))
	if c, src := lookupCountColor(); c.bg != defaultCountColor || src != "default" {
		t.Fatalf("missing theme = %v from %s", c, src)
	}
}

func TestAccentFromVariant(t *testing.T) {
	v := dbus.MakeVariant([]interface{}{0.2, 0.4, 1.0})
	if c, ok := accentFromVariant(v); !ok || c != (color.RGBA{51, 102, 255, 0xff}) {
		t.Fatalf("accent = %v %v", c, ok)
	}
	if c, ok := accentFromVariant(dbus.MakeVariant(v)); !ok || c.B != 255 {
		t.Fatalf("wrapped accent = %v %v", c, ok)
	}
	// Out of range means the person chose no accent color.
	if _, ok := accentFromVariant(dbus.MakeVariant([]interface{}{-1.0, -1.0, -1.0})); ok {
		t.Fatal("no accent color chosen")
	}
	if _, ok := accentFromVariant(dbus.MakeVariant("blue")); ok {
		t.Fatal("odd answer")
	}
}

func TestCountColorSignal(t *testing.T) {
	yes := []*dbus.Signal{
		{Name: "ca.desrt.dconf.Writer.Notify", Body: []interface{}{"/org/cinnamon/theme/name", []string{""}, "t"}},
		{Name: "ca.desrt.dconf.Writer.Notify", Body: []interface{}{"/org/cinnamon/", []string{"theme/name"}, "t"}},
		{Name: "org.freedesktop.portal.Settings.SettingChanged", Body: []interface{}{"org.freedesktop.appearance", "accent-color", dbus.MakeVariant(1)}},
	}
	no := []*dbus.Signal{
		{Name: "ca.desrt.dconf.Writer.Notify", Body: []interface{}{"/org/cinnamon/desktop/interface/gtk-theme", []string{""}, "t"}},
		{Name: "ca.desrt.dconf.Writer.Notify", Body: []interface{}{}},
		{Name: "org.freedesktop.portal.Settings.SettingChanged", Body: []interface{}{"org.freedesktop.appearance", "color-scheme", dbus.MakeVariant(1)}},
		{Name: "org.freedesktop.Notifications.ActionInvoked", Body: []interface{}{uint32(1), "default"}},
	}
	for _, s := range yes {
		if !countColorSignal(s) {
			t.Errorf("should look again after %v", s.Body)
		}
	}
	for _, s := range no {
		if countColorSignal(s) {
			t.Errorf("should ignore %s %v", s.Name, s.Body)
		}
	}
}

// Read-only: what this desktop gives. LIBRE_MAIL_TRAY_COLOR_TEST=1.
func TestLiveCountColor(t *testing.T) {
	if os.Getenv("LIBRE_MAIL_TRAY_COLOR_TEST") == "" {
		t.Skip("set LIBRE_MAIL_TRAY_COLOR_TEST=1")
	}
	c, src := lookupCountColor()
	t.Logf("count badge %s, number %s, from %s", hexColor(c.bg), hexColor(c.fg), src)
}

// Theme switches are noticed. Run only on a private session bus, because it
// sends a made-up "setting changed" notice:
// LIBRE_MAIL_TRAY_BUS_TEST=1 dbus-run-session -- go test -run TestWatchCountColor
func TestWatchCountColor(t *testing.T) {
	if os.Getenv("LIBRE_MAIL_TRAY_BUS_TEST") == "" {
		t.Skip("set LIBRE_MAIL_TRAY_BUS_TEST=1 and use dbus-run-session")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CURRENT_DESKTOP", "X-Cinnamon")
	for name, hex := range map[string]string{"Greeny": "#2a9d4a", "Pinky": "#e54980"} {
		p := filepath.Join(home, ".themes", name, "cinnamon", "cinnamon.css")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(".grouped-window-list-badge { background-color: "+hex+"; }"), 0o644)
	}
	var mu sync.Mutex
	theme := "Greeny"
	old := cinnamonThemeName
	t.Cleanup(func() { cinnamonThemeName = old })
	cinnamonThemeName = func() (string, bool) { mu.Lock(); defer mu.Unlock(); return theme, true }
	changed := make(chan struct{}, 4)
	watchCountColor(func() { changed <- struct{}{} })
	if hexColor(currentCountColor().bg) != "#2a9d4a" {
		t.Fatalf("start: %v", currentCountColor())
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("the first lookup did not announce its color")
	}
	mu.Lock()
	theme = "Pinky"
	mu.Unlock()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatal(err)
	}
	// An unrelated setting first: no new lookup.
	conn.Emit("/ca/desrt/dconf/Writer/user", "ca.desrt.dconf.Writer.Notify", "/org/cinnamon/desktop/interface/gtk-theme", []string{""}, "x")
	conn.Emit("/ca/desrt/dconf/Writer/user", "ca.desrt.dconf.Writer.Notify", "/org/cinnamon/theme/name", []string{""}, "y")
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Fatal("the theme switch was not noticed")
	}
	if hexColor(currentCountColor().bg) != "#e54980" {
		t.Fatalf("after the switch: %v", currentCountColor())
	}
}
