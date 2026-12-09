package main

import (
	"context"
	"image/color"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/godbus/dbus/v5"
)

// lookupCountColor asks the desktop for the count badge's colors. Any
// failure falls back quietly to the default blue; it never breaks the icon.
func lookupCountColor() (badgeColors, string) {
	if isCinnamon() {
		if c, ok := cinnamonBadgeColors(); ok {
			return c, "Cinnamon theme"
		}
	}
	if c, ok := portalAccentColor(); ok {
		return badgeColors{c, textOn(c)}, "desktop accent color"
	}
	return badgeColors{defaultCountColor, textOn(defaultCountColor)}, "default"
}

func isCinnamon() bool {
	for _, d := range strings.Split(os.Getenv("XDG_CURRENT_DESKTOP"), ":") {
		if strings.EqualFold(d, "X-Cinnamon") || strings.EqualFold(d, "Cinnamon") {
			return true
		}
	}
	return false
}

// cinnamonThemeName reads the theme chosen under Themes → Desktop. A
// variable so tests can stand in for gsettings.
var cinnamonThemeName = func() (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "gsettings", "get", "org.cinnamon.theme", "name").Output()
	if err != nil {
		return "", false
	}
	return strings.Trim(strings.TrimSpace(string(out)), `'"`), true
}

func cinnamonBadgeColors() (badgeColors, bool) {
	name, ok := cinnamonThemeName()
	if !ok {
		return badgeColors{}, false
	}
	path, ok := cinnamonThemeFile(name)
	if !ok {
		return badgeColors{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return badgeColors{}, false
	}
	defer f.Close()
	css, err := io.ReadAll(io.LimitReader(f, 4<<20))
	if err != nil {
		return badgeColors{}, false
	}
	return themeBadgeColors(string(css))
}

// cinnamonThemeFile finds a Cinnamon theme's style sheet where Cinnamon
// looks for it. An empty name is Cinnamon's own default theme.
func cinnamonThemeFile(name string) (string, bool) {
	var dirs []string
	if name == "" {
		dirs = []string{"/usr/share/cinnamon/theme"}
	} else {
		if strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
			return "", false
		}
		home, _ := os.UserHomeDir()
		data := os.Getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		sys := os.Getenv("XDG_DATA_DIRS")
		if sys == "" {
			sys = "/usr/local/share:/usr/share"
		}
		roots := []string{filepath.Join(home, ".themes"), filepath.Join(data, "themes")}
		for _, d := range strings.Split(sys, ":") {
			if d != "" {
				roots = append(roots, filepath.Join(d, "themes"))
			}
		}
		for _, r := range roots {
			dirs = append(dirs, filepath.Join(r, name, "cinnamon"))
		}
	}
	for _, d := range dirs {
		p := filepath.Join(d, "cinnamon.css")
		if st, err := os.Stat(p); err == nil && st.Mode().IsRegular() {
			return p, true
		}
	}
	return "", false
}

// portalAccentColor asks the desktop's standard settings service (GNOME,
// KDE and others) for the accent color the person chose.
func portalAccentColor() (c color.RGBA, ok bool) {
	conn, err := dbus.SessionBus()
	if err != nil {
		return c, false
	}
	obj := conn.Object("org.freedesktop.portal.Desktop", "/org/freedesktop/portal/desktop")
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var v dbus.Variant
	if err := obj.CallWithContext(ctx, "org.freedesktop.portal.Settings.ReadOne", 0, "org.freedesktop.appearance", "accent-color").Store(&v); err != nil {
		return c, false
	}
	return accentFromVariant(v)
}

// accentFromVariant reads the accent color answer: three numbers from 0 to
// 1 (red, green, blue). Numbers outside that range mean "none chosen".
func accentFromVariant(v dbus.Variant) (color.RGBA, bool) {
	val := v.Value()
	for i := 0; i < 3; i++ { // older services wrap the answer once more
		inner, ok := val.(dbus.Variant)
		if !ok {
			break
		}
		val = inner.Value()
	}
	parts, ok := val.([]interface{})
	if !ok || len(parts) != 3 {
		return color.RGBA{}, false
	}
	var c [3]uint8
	for i, p := range parts {
		f, ok := p.(float64)
		if !ok || f < 0 || f > 1 {
			return color.RGBA{}, false
		}
		c[i] = uint8(f*255 + 0.5)
	}
	return color.RGBA{c[0], c[1], c[2], 0xff}, true
}

// watchCountColor looks up the badge colors now, and again whenever the
// Cinnamon theme or the desktop's accent color changes, calling onChange
// when the colors are different. Without a session bus it only looks once.
func watchCountColor(onChange func()) {
	update := func() {
		c, source := lookupCountColor()
		if setCountColor(c) {
			logf("mail count color: %s (%s)", hexColor(c.bg), source)
			onChange()
		}
	}
	update()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return
	}
	// dconf announces every changed setting; the portal announces accent
	// color changes. Only the two we care about lead to a new lookup.
	_ = conn.AddMatchSignal(dbus.WithMatchInterface("ca.desrt.dconf.Writer"), dbus.WithMatchMember("Notify"))
	_ = conn.AddMatchSignal(dbus.WithMatchInterface("org.freedesktop.portal.Settings"), dbus.WithMatchMember("SettingChanged"))
	ch := make(chan *dbus.Signal, 32)
	conn.Signal(ch)
	go func() {
		var timer *time.Timer
		for sig := range ch {
			if !countColorSignal(sig) {
				continue
			}
			// A theme switch can send several notices at once: look once,
			// a moment after the last one.
			if timer != nil {
				timer.Stop()
			}
			timer = time.AfterFunc(400*time.Millisecond, update)
		}
	}()
}

func countColorSignal(sig *dbus.Signal) bool {
	switch sig.Name {
	case "ca.desrt.dconf.Writer.Notify":
		if len(sig.Body) < 1 {
			return false
		}
		path, _ := sig.Body[0].(string)
		return strings.HasPrefix(path, "/org/cinnamon/theme/") || path == "/org/cinnamon/"
	case "org.freedesktop.portal.Settings.SettingChanged":
		if len(sig.Body) < 2 {
			return false
		}
		ns, _ := sig.Body[0].(string)
		key, _ := sig.Body[1].(string)
		return ns == "org.freedesktop.appearance" && key == "accent-color"
	}
	return false
}
