package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"path"
	"strings"
	"sync/atomic"
	"time"
)

// The Settings page is served only to this computer (127.0.0.1) on a port
// chosen at start, and only to a browser that came through the link the tray
// menu opens: the link carries a key that changes every time the app starts.

//go:embed web
var webFiles embed.FS

type webUI struct {
	app      *App
	port     int
	key      string
	srv      *http.Server
	lastUsed atomic.Int64 // when the Settings page last asked for anything (Unix seconds)
}

// inUse reports whether the Settings page was open recently. An open page
// asks for the status every few seconds while it can be seen.
func (w *webUI) inUse(within time.Duration) bool {
	return w != nil && time.Since(time.Unix(w.lastUsed.Load(), 0)) < within
}

func startWeb(app *App) (*webUI, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return nil, err
	}
	w := &webUI{app: app, port: ln.Addr().(*net.TCPAddr).Port, key: hex.EncodeToString(b)}
	mux := http.NewServeMux()
	mux.HandleFunc("/", w.page)
	mux.HandleFunc("/api/state", w.apiState)
	mux.HandleFunc("/api/status", w.apiStatus)
	mux.HandleFunc("/api/prefs", w.apiPrefs)
	mux.HandleFunc("/api/account/save", w.apiAccountSave)
	mux.HandleFunc("/api/account/delete", w.apiAccountDelete)
	mux.HandleFunc("/api/account/undo", w.apiAccountUndo)
	mux.HandleFunc("/api/account/test", w.apiAccountTest)
	mux.HandleFunc("/api/account/discover", w.apiAccountDiscover)
	mux.HandleFunc("/api/folders", w.apiFolders)
	mux.HandleFunc("/api/check", w.apiCheck)
	mux.HandleFunc("/api/update", w.apiUpdate)
	mux.HandleFunc("/api/update/check", w.apiUpdateCheck)
	mux.HandleFunc("/api/update/install", w.apiUpdateInstall)
	w.srv = &http.Server{
		Handler:           w.guard(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go w.srv.Serve(ln)
	return w, nil
}

func (w *webUI) origin() string { return fmt.Sprintf("http://127.0.0.1:%d", w.port) }

func (w *webUI) url(section string) string {
	u := fmt.Sprintf("%s/?key=%s", w.origin(), w.key)
	if section != "" {
		u += "#" + section
	}
	return u
}

func (w *webUI) keyOK(k string) bool {
	return subtle.ConstantTimeCompare([]byte(k), []byte(w.key)) == 1
}

// guard refuses requests for other host names (DNS rebinding), requests
// without the key, and changes that do not come from the page itself.
func (w *webUI) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		host := r.Host
		if host != fmt.Sprintf("127.0.0.1:%d", w.port) && host != fmt.Sprintf("localhost:%d", w.port) {
			http.Error(rw, "This address is not served here.", http.StatusForbidden)
			return
		}
		rw.Header().Set("X-Frame-Options", "DENY")
		rw.Header().Set("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		rw.Header().Set("Referrer-Policy", "no-referrer")
		rw.Header().Set("Cache-Control", "no-store")

		// The link from the tray menu sets a cookie and is then replaced by a
		// clean address, so the key does not stay in the address bar.
		if k := r.URL.Query().Get("key"); k != "" && r.URL.Path == "/" {
			if !w.keyOK(k) {
				w.expired(rw)
				return
			}
			http.SetCookie(rw, &http.Cookie{Name: "lmt", Value: w.key, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(rw, r, "/", http.StatusSeeOther)
			return
		}
		c, err := r.Cookie("lmt")
		if err != nil || !w.keyOK(c.Value) {
			w.expired(rw)
			return
		}
		w.lastUsed.Store(time.Now().Unix())
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if o := r.Header.Get("Origin"); o != "" && o != w.origin() && o != fmt.Sprintf("http://localhost:%d", w.port) {
				http.Error(rw, "Changes are accepted only from the Settings page.", http.StatusForbidden)
				return
			}
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(rw, "Changes are accepted only from the Settings page.", http.StatusUnsupportedMediaType)
				return
			}
			r.Body = http.MaxBytesReader(rw, r.Body, 64<<10)
		}
		next.ServeHTTP(rw, r)
	})
}

func (w *webUI) expired(rw http.ResponseWriter) {
	rw.Header().Set("Content-Type", "text/html; charset=utf-8")
	rw.WriteHeader(http.StatusForbidden)
	fmt.Fprint(rw, `<!doctype html><meta charset="utf-8"><title>Libre Mail Tray</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:36rem;margin:4rem auto;padding:0 1rem;color:#1d2330;background:#f6f7f9}
@media (prefers-color-scheme:dark){body{color:#e6e8ec;background:#15181d}}</style>
<h1>Open Settings from the tray</h1>
<p>This page can only be opened through Libre Mail Tray itself, and the link changes every time the app starts. Right-click the envelope icon in the system tray and choose <strong>Settings…</strong>.</p>`)
}

func (w *webUI) page(rw http.ResponseWriter, r *http.Request) {
	p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
	if p == "" {
		p = "index.html"
	}
	if p == "icon.png" {
		rw.Header().Set("Content-Type", "image/png")
		rw.Write(appIconPNG(80))
		return
	}
	data, err := fs.ReadFile(webFiles, "web/"+p)
	if err != nil {
		http.NotFound(rw, r)
		return
	}
	if t := mime.TypeByExtension(path.Ext(p)); t != "" {
		rw.Header().Set("Content-Type", t)
	}
	rw.Write(data)
}

func writeJSON(rw http.ResponseWriter, v any) {
	rw.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(rw).Encode(v)
}

func writeErr(rw http.ResponseWriter, msg string) {
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(rw).Encode(map[string]string{"error": msg})
}

func readJSON(rw http.ResponseWriter, r *http.Request, v any) bool {
	if r.Method != http.MethodPost {
		writeErr(rw, "This address only accepts changes from the Settings page.")
		return false
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			writeErr(rw, "The request was too large.")
		} else {
			writeErr(rw, "The request could not be read. Reload the page and try again.")
		}
		return false
	}
	return true
}

type stateResponse struct {
	Version      string        `json:"version"`
	Prefs        Prefs         `json:"prefs"`
	Accounts     []AccountView `json:"accounts"`
	Warning      string        `json:"warning,omitempty"`
	Count        int           `json:"count"`
	Mode         string        `json:"mode"`
	Autostart    bool          `json:"autostart"`
	MailApps     []MailApp     `json:"mailApps"`
	DefaultApp   string        `json:"defaultApp"`
	MailAppIssue string        `json:"mailAppIssue,omitempty"`
	Removed      *Account      `json:"removed,omitempty"`
	Update       *UpdateView   `json:"update,omitempty"`
}

func (w *webUI) state(full bool) stateResponse {
	cfg, views, warning, s := w.app.hub.Snapshot(full)
	resp := stateResponse{
		Version:  version,
		Prefs:    cfg.Prefs,
		Accounts: views,
		Warning:  warning,
		Count:    s.Count,
		Mode:     s.Mode,
		Removed:  w.app.hub.RemovedAccount(),
	}
	if resp.Accounts == nil {
		resp.Accounts = []AccountView{}
	}
	if full {
		resp.Autostart = autostartEnabled()
		resp.MailApps = listMailApps()
		if resp.MailApps == nil {
			resp.MailApps = []MailApp{}
		}
		resp.DefaultApp = defaultMailAppID()
		u := w.app.updates.View()
		resp.Update = &u
		if _, err := findMailApp(cfg.Prefs.MailApp); err != nil {
			resp.MailAppIssue = err.Error()
		}
	}
	return resp
}

func (w *webUI) apiState(rw http.ResponseWriter, r *http.Request)  { writeJSON(rw, w.state(true)) }
func (w *webUI) apiStatus(rw http.ResponseWriter, r *http.Request) { writeJSON(rw, w.state(false)) }

func (w *webUI) apiPrefs(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		Prefs     Prefs `json:"prefs"`
		Autostart *bool `json:"autostart"`
	}
	if !readJSON(rw, r, &in) {
		return
	}
	if in.Autostart != nil {
		if err := setAutostart(*in.Autostart); err != nil {
			writeErr(rw, fmt.Sprintf("The start-at-login setting could not be changed: %v", err))
			return
		}
	}
	if err := w.app.hub.UpdateConfig(func(c *Config) error {
		c.Prefs = in.Prefs
		return nil
	}); err != nil {
		writeErr(rw, err.Error())
		return
	}
	w.app.updateMailAppItem()
	writeJSON(rw, w.state(true))
}

type accountInput struct {
	Account
	Password string `json:"password"`
}

func (w *webUI) apiAccountSave(rw http.ResponseWriter, r *http.Request) {
	var in accountInput
	if !readJSON(rw, r, &in) {
		return
	}
	a := in.Account
	isNew := a.ID == ""
	if isNew {
		a.ID = newID()
		a.Folders = []string{"INBOX"}
		if in.Password == "" {
			writeErr(rw, "Enter the password for this mailbox.")
			return
		}
	}
	a.normalize()
	if err := a.validate(); err != nil {
		writeErr(rw, err.Error())
		return
	}
	if in.Password != "" {
		if err := setPassword(a.ID, in.Password); err != nil {
			writeErr(rw, "The password could not be saved in the system's password store. If the store is locked, unlock it and try again. ("+err.Error()+")")
			return
		}
	}
	err := w.app.hub.UpdateConfig(func(c *Config) error {
		if isNew {
			c.Accounts = append(c.Accounts, a)
			return nil
		}
		old, _ := c.account(a.ID)
		if old == nil {
			return errors.New("This account no longer exists. Reload the page.")
		}
		a.Folders = old.Folders
		*old = a
		return nil
	})
	if err != nil {
		if isNew {
			_ = deletePassword(a.ID)
		}
		writeErr(rw, err.Error())
		return
	}
	if !isNew && in.Password != "" {
		w.app.hub.RestartAccount(a.ID)
	}
	writeJSON(rw, map[string]any{"id": a.ID, "state": w.state(true)})
}

func (w *webUI) apiAccountDelete(rw http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !readJSON(rw, r, &in) {
		return
	}
	if err := w.app.hub.RemoveAccount(in.ID); err != nil {
		writeErr(rw, err.Error())
		return
	}
	writeJSON(rw, w.state(true))
}

func (w *webUI) apiAccountUndo(rw http.ResponseWriter, r *http.Request) {
	var in struct{ ID string }
	if !readJSON(rw, r, &in) {
		return
	}
	if err := w.app.hub.UndoRemove(in.ID); err != nil {
		writeErr(rw, err.Error())
		return
	}
	writeJSON(rw, w.state(true))
}

// passwordFor uses the typed password, or the saved one when the field was left empty.
func passwordFor(id, typed string) (string, error) {
	if typed != "" {
		return typed, nil
	}
	if id == "" {
		return "", errNoPassword
	}
	return getPassword(id)
}

func (w *webUI) apiAccountTest(rw http.ResponseWriter, r *http.Request) {
	var in accountInput
	if !readJSON(rw, r, &in) {
		return
	}
	a := in.Account
	if a.ID != "" {
		if saved, _ := w.app.hub.Config().account(a.ID); saved != nil {
			a.Folders = saved.Folders
		}
	}
	a.normalize()
	if err := a.validate(); err != nil {
		writeErr(rw, err.Error())
		return
	}
	pw, err := passwordFor(a.ID, in.Password)
	if err != nil {
		if errors.Is(err, errNoPassword) {
			writeErr(rw, "Enter the password for this mailbox first.")
		} else {
			writeErr(rw, testWording(explain(err, &a), &a))
		}
		return
	}
	n, err := testAccount(&a, pw)
	if err != nil {
		p := explain(err, &a)
		writeJSON(rw, map[string]any{"ok": false, "plain": testWording(p, &a), "detail": p.Detail})
		return
	}
	folder := "“" + a.Folders[0] + "”"
	if strings.EqualFold(a.Folders[0], "INBOX") {
		folder = "the inbox"
	}
	writeJSON(rw, map[string]any{"ok": true, "plain": loginWorked(n, folder)})
}

// apiAccountDiscover finds the settings for an email address and, when a
// password was typed, logs in once to check them (like Thunderbird's account
// setup). Nothing is saved here.
func (w *webUI) apiAccountDiscover(rw http.ResponseWriter, r *http.Request) {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if !readJSON(rw, r, &in) {
		return
	}
	_, domain, err := splitEmail(in.Email)
	if err != nil {
		writeErr(rw, err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 40*time.Second)
	defer cancel()
	f, err := w.app.discover(ctx, in.Email)
	if err != nil {
		writeErr(rw, err.Error())
		return
	}
	if f == nil {
		writeJSON(rw, map[string]any{
			"found": false,
			"plain": fmt.Sprintf("Libre Mail Tray could not find the settings for %s. You can enter them yourself, and your mail provider's help pages list the IMAP server name and port.", domain),
		})
		return
	}
	out := map[string]any{"found": true, "settings": f, "where": foundWording(f)}
	if in.Password == "" {
		writeJSON(rw, out)
		return
	}
	a := Account{Host: f.Host, Port: f.Port, Security: f.Security, Username: f.Username}
	a.normalize()
	n, err := testAccount(&a, in.Password)
	if err != nil {
		p := explain(err, &a)
		out["ok"], out["plain"], out["detail"] = false, testWording(p, &a), p.Detail
	} else {
		out["ok"], out["plain"] = true, loginWorked(n, "the inbox")
	}
	writeJSON(rw, out)
}

func loginWorked(n int, folder string) string {
	if n == 1 {
		return fmt.Sprintf("The connection works. Libre Mail Tray logged in and found 1 message in %s.", folder)
	}
	return fmt.Sprintf("The connection works. Libre Mail Tray logged in and found %d messages in %s.", n, folder)
}

func (w *webUI) apiFolders(rw http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		id := r.URL.Query().Get("id")
		a, _ := w.app.hub.Config().account(id)
		if a == nil {
			writeErr(rw, "This account no longer exists. Reload the page.")
			return
		}
		pw, err := getPassword(id)
		if err != nil {
			writeErr(rw, testWording(explain(err, a), a))
			return
		}
		names, err := listFolders(a, pw)
		if err != nil {
			p := explain(err, a)
			writeJSON(rw, map[string]any{"error": testWording(p, a), "detail": p.Detail})
			return
		}
		watched := map[string]bool{}
		for _, f := range a.Folders {
			watched[f] = true
		}
		type folder struct {
			Name    string `json:"name"`
			Watched bool   `json:"watched"`
			Missing bool   `json:"missing,omitempty"`
		}
		var out []folder
		found := map[string]bool{}
		for _, n := range names {
			found[n] = true
			out = append(out, folder{Name: n, Watched: watched[n]})
		}
		for _, f := range a.Folders {
			if !found[f] {
				out = append(out, folder{Name: f, Watched: true, Missing: true})
			}
		}
		writeJSON(rw, map[string]any{"folders": sortFolders(out, func(f folder) string { return f.Name })})
		return
	}
	var in struct {
		ID      string
		Folders []string
	}
	if !readJSON(rw, r, &in) {
		return
	}
	if len(in.Folders) == 0 {
		writeErr(rw, "Choose at least one folder to watch. To stop watching this account, untick “Watch this account” instead.")
		return
	}
	err := w.app.hub.UpdateConfig(func(c *Config) error {
		a, _ := c.account(in.ID)
		if a == nil {
			return errors.New("This account no longer exists. Reload the page.")
		}
		// The inbox stays first, because the first folder is watched instantly.
		var inbox, rest []string
		for _, f := range in.Folders {
			if strings.EqualFold(f, "INBOX") {
				inbox = append(inbox, f)
			} else {
				rest = append(rest, f)
			}
		}
		a.Folders = append(inbox, rest...)
		return nil
	})
	if err != nil {
		writeErr(rw, err.Error())
		return
	}
	writeJSON(rw, w.state(true))
}

// sortFolders puts the inbox first and keeps the server's order otherwise.
func sortFolders[T any](in []T, name func(T) string) []T {
	var inbox, rest []T
	for _, f := range in {
		if strings.EqualFold(name(f), "INBOX") {
			inbox = append(inbox, f)
		} else {
			rest = append(rest, f)
		}
	}
	return append(inbox, rest...)
}

func (w *webUI) apiCheck(rw http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(rw, r, &in) {
		return
	}
	w.app.hub.CheckNow()
	writeJSON(rw, map[string]bool{"ok": true})
}

func (w *webUI) apiUpdate(rw http.ResponseWriter, r *http.Request) {
	writeJSON(rw, w.app.updates.View())
}

// apiUpdateCheck asks for the newest version now. It waits for the answer
// (git gives up after two minutes at most).
func (w *webUI) apiUpdateCheck(rw http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(rw, r, &in) {
		return
	}
	if err := w.app.updates.Check(); err != nil {
		writeErr(rw, err.Error())
		return
	}
	writeJSON(rw, w.app.updates.View())
}

// apiUpdateInstall starts installing the newer version in the background;
// the page follows its progress through /api/update.
func (w *webUI) apiUpdateInstall(rw http.ResponseWriter, r *http.Request) {
	var in struct{}
	if !readJSON(rw, r, &in) {
		return
	}
	if v := w.app.updates.View(); !v.Possible || !v.Available || v.Busy != "" {
		writeErr(rw, "There is nothing to install right now. Reload the page to see the current state.")
		return
	}
	go func() { _ = w.app.updates.Install() }()
	writeJSON(rw, map[string]bool{"ok": true})
}
