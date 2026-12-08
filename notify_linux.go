package main

import (
	"sync"

	"github.com/godbus/dbus/v5"
)

// dbusNotifier shows the one new-mail notification through the desktop's
// notification service (org.freedesktop.Notifications). The same
// notification is updated in place instead of piling up new ones.
type dbusNotifier struct {
	mu      sync.Mutex
	conn    *dbus.Conn
	id      uint32
	icon    string
	onClick func()
}

func newNotifier(iconPath string, onClick func()) (*dbusNotifier, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, err
	}
	n := &dbusNotifier{conn: conn, icon: iconPath, onClick: onClick}
	if err := conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.Notifications"),
		dbus.WithMatchObjectPath("/org/freedesktop/Notifications"),
	); err != nil {
		return nil, err
	}
	ch := make(chan *dbus.Signal, 16)
	conn.Signal(ch)
	go n.listen(ch)
	return n, nil
}

func (n *dbusNotifier) listen(ch chan *dbus.Signal) {
	for sig := range ch {
		if len(sig.Body) < 2 {
			continue
		}
		id, _ := sig.Body[0].(uint32)
		n.mu.Lock()
		ours := id != 0 && id == n.id
		if ours && sig.Name == "org.freedesktop.Notifications.NotificationClosed" {
			n.id = 0
		}
		n.mu.Unlock()
		if ours && sig.Name == "org.freedesktop.Notifications.ActionInvoked" && n.onClick != nil {
			go n.onClick()
		}
	}
}

func (n *dbusNotifier) Show(summary, body string, stay bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	urgency := byte(1)
	timeout := int32(-1)
	if stay {
		// Critical notifications stay until the person clicks them.
		urgency = 2
		timeout = 0
	}
	hints := map[string]dbus.Variant{
		"urgency":       dbus.MakeVariant(urgency),
		"category":      dbus.MakeVariant("email.arrived"),
		"desktop-entry": dbus.MakeVariant("libre-mail-tray"),
	}
	obj := n.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	call := obj.Call("org.freedesktop.Notifications.Notify", 0,
		"Libre Mail Tray", n.id, n.icon, summary, body,
		[]string{"default", "Open mail"}, hints, timeout)
	if call.Err != nil {
		logf("notification failed: %v", call.Err)
		return
	}
	var id uint32
	if call.Store(&id) == nil {
		n.id = id
	}
}

func (n *dbusNotifier) Close() {
	n.mu.Lock()
	id := n.id
	n.id = 0
	n.mu.Unlock()
	if id == 0 {
		return
	}
	obj := n.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	obj.Call("org.freedesktop.Notifications.CloseNotification", 0, id)
}

// Note shows a short, ordinary notification (for example when the mail
// program could not be started). It does not replace the new-mail one.
func (n *dbusNotifier) Note(msg string) {
	obj := n.conn.Object("org.freedesktop.Notifications", "/org/freedesktop/Notifications")
	obj.Call("org.freedesktop.Notifications.Notify", 0, "Libre Mail Tray", uint32(0), n.icon,
		"Libre Mail Tray", msg, []string{}, map[string]dbus.Variant{}, int32(-1))
}
