package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Account is one IMAP mailbox to watch. The password is never stored here;
// it lives in the system password store under the account's ID.
type Account struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Host     string   `json:"host"`
	Port     int      `json:"port"`
	Security string   `json:"security"` // "tls" (SSL/TLS) or "starttls"
	Username string   `json:"username"`
	Folders  []string `json:"folders"` // watched folders; the first one is watched instantly
	Enabled  bool     `json:"enabled"`
}

// Prefs are the app-wide settings.
type Prefs struct {
	BadgeMode     string `json:"badgeMode"`     // "since-click" or "unread"
	Notify        bool   `json:"notify"`        // show a notification for new mail
	NotifyStay    bool   `json:"notifyStay"`    // keep it on screen until clicked
	NotifyDetails bool   `json:"notifyDetails"` // include sender and subject
	ClickWhenOpen string `json:"clickWhenOpen"` // "close", "front" or "minimize"
	MailApp       string `json:"mailApp"`       // desktop file ID; "" = system default
	AutoUpdate    bool   `json:"autoUpdate"`    // check once a day and install new versions
}

type Config struct {
	Version  int       `json:"version"`
	Accounts []Account `json:"accounts"`
	Prefs    Prefs     `json:"prefs"`
}

const (
	BadgeSinceClick  = "since-click"
	BadgeUnread      = "unread"
	ClickClose       = "close"
	ClickFront       = "front"
	ClickMinimize    = "minimize"
	SecurityTLS      = "tls"
	SecuritySTARTTLS = "starttls"
)

func defaultConfig() *Config {
	return &Config{
		Version: 1,
		Prefs: Prefs{
			BadgeMode:     BadgeSinceClick,
			Notify:        true,
			NotifyStay:    true,
			NotifyDetails: true,
			ClickWhenOpen: ClickClose,
			AutoUpdate:    true,
		},
	}
}

func configDir() string {
	if d := os.Getenv("LIBRE_MAIL_TRAY_CONFIG"); d != "" {
		return d
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = filepath.Join(os.Getenv("HOME"), ".config")
	}
	return filepath.Join(d, "libre-mail-tray")
}

func stateDir() string {
	if d := os.Getenv("LIBRE_MAIL_TRAY_STATE"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_STATE_HOME"); d != "" {
		return filepath.Join(d, "libre-mail-tray")
	}
	return filepath.Join(os.Getenv("HOME"), ".local", "state", "libre-mail-tray")
}

func configPath() string { return filepath.Join(configDir(), "settings.json") }

// loadConfig reads the settings file. A missing file gives the defaults. A
// damaged file is moved aside (never silently replaced) and reported through
// the returned warning.
func loadConfig(path string) (cfg *Config, warning string) {
	cfg = defaultConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, ""
	}
	if err != nil {
		return cfg, fmt.Sprintf("The settings file could not be read (%v). Libre Mail Tray started with default settings and will not overwrite the file until you change a setting.", err)
	}
	loaded := defaultConfig()
	if err := json.Unmarshal(data, loaded); err != nil {
		aside := path + ".damaged-" + time.Now().UTC().Format("20060102T150405Z")
		if rerr := os.Rename(path, aside); rerr != nil {
			return cfg, fmt.Sprintf("The settings file is damaged and could not be moved aside (%v). Libre Mail Tray started with default settings.", rerr)
		}
		return cfg, fmt.Sprintf("The settings file was damaged, so Libre Mail Tray started with default settings. The damaged file was kept as %s.", aside)
	}
	loaded.normalize()
	return loaded, ""
}

// normalize fills in values that older or hand-edited files may lack.
func (c *Config) normalize() {
	d := defaultConfig().Prefs
	if c.Prefs.BadgeMode != BadgeSinceClick && c.Prefs.BadgeMode != BadgeUnread {
		c.Prefs.BadgeMode = d.BadgeMode
	}
	switch c.Prefs.ClickWhenOpen {
	case ClickClose, ClickFront, ClickMinimize:
	default:
		c.Prefs.ClickWhenOpen = d.ClickWhenOpen
	}
	seen := map[string]bool{}
	out := c.Accounts[:0]
	for _, a := range c.Accounts {
		if a.ID == "" || seen[a.ID] {
			a.ID = newID()
		}
		seen[a.ID] = true
		a.normalize()
		out = append(out, a)
	}
	c.Accounts = out
}

func (a *Account) normalize() {
	a.Host = strings.TrimSpace(a.Host)
	a.Username = strings.TrimSpace(a.Username)
	a.Name = strings.TrimSpace(a.Name)
	if a.Security != SecuritySTARTTLS {
		a.Security = SecurityTLS
	}
	if a.Port <= 0 || a.Port > 65535 {
		if a.Security == SecuritySTARTTLS {
			a.Port = 143
		} else {
			a.Port = 993
		}
	}
	var folders []string
	seen := map[string]bool{}
	for _, f := range a.Folders {
		if f == "" || seen[f] {
			continue
		}
		seen[f] = true
		folders = append(folders, f)
	}
	if len(folders) == 0 {
		folders = []string{"INBOX"}
	}
	a.Folders = folders
}

// DisplayName is the account's name, or its user name when it has none.
func (a *Account) DisplayName() string {
	if a.Name != "" {
		return a.Name
	}
	return a.Username
}

// validate checks the fields a person types and returns a plain sentence
// for the first problem found.
func (a *Account) validate() error {
	h := a.Host
	switch {
	case h == "":
		return errors.New("Enter the name of your mail server, for example imap.example.com.")
	case strings.Contains(h, "://"):
		return errors.New("Enter only the server name, without imap:// or https:// in front of it.")
	case strings.ContainsAny(h, " /\\@"):
		return errors.New("The server name cannot contain spaces, slashes or an @ sign. Enter only the name, for example imap.example.com.")
	case a.Username == "":
		return errors.New("Enter the user name for this mailbox. It is usually your full email address.")
	case a.Port < 1 || a.Port > 65535:
		return errors.New("The port must be a number between 1 and 65535. Most servers use 993 for SSL/TLS and 143 for STARTTLS.")
	}
	return nil
}

func newID() string {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())
	}
	return hex.EncodeToString(b)
}

// writeFileAtomic writes to a temporary file in the same folder and renames
// it over the target, so a crash never leaves a half-written file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		return err
	}
	return os.Rename(name, path)
}

func saveConfig(path string, c *Config) error {
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o600)
}

// clone returns a deep copy, so callers can change it without locks.
func (c *Config) clone() *Config {
	n := *c
	n.Accounts = make([]Account, len(c.Accounts))
	for i, a := range c.Accounts {
		a.Folders = append([]string(nil), a.Folders...)
		n.Accounts[i] = a
	}
	return &n
}

func (c *Config) account(id string) (*Account, int) {
	for i := range c.Accounts {
		if c.Accounts[i].ID == id {
			return &c.Accounts[i], i
		}
	}
	return nil, -1
}
