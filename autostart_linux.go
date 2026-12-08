package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Start at login uses the shared autostart folder that Cinnamon, GNOME, KDE,
// Xfce and MATE all read (the XDG autostart specification). The entry shows up
// in the desktop's own "Startup Applications" list.

func autostartPath() string {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		dir = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(dir, "autostart", "libre-mail-tray.desktop")
}

func autostartEnabled() bool {
	e, err := desktopEntry(autostartPath())
	if err != nil {
		return false
	}
	return e["Hidden"] != "true" && e["X-GNOME-Autostart-enabled"] != "false"
}

func quoteExecArg(s string) string {
	if !strings.ContainsAny(s, " \t\"'\\$`") {
		return s
	}
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", `$`, `\$`)
	return `"` + r.Replace(s) + `"`
}

func setAutostart(on bool) error {
	path := autostartPath()
	if !on {
		err := os.Remove(path)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	content := "[Desktop Entry]\n" +
		"Type=Application\n" +
		"Name=Libre Mail Tray\n" +
		"Comment=Shows new mail in the system tray\n" +
		"Exec=" + quoteExecArg(exe) + " --background\n" +
		"Icon=libre-mail-tray\n" +
		"X-GNOME-Autostart-enabled=true\n" +
		"X-GNOME-Autostart-Delay=5\n"
	return writeFileAtomic(path, []byte(content), 0o644)
}
