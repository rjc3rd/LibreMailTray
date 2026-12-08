package main

import (
	"bytes"
	"errors"
	"os"
	"strings"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

// Polite window handling on X11 through the window manager (EWMH): the same
// request a taskbar sends when you choose "Close" or click a window's button.

type x11 struct {
	c    *xgb.Conn
	root xproto.Window
}

func openX11() (*x11, error) {
	if os.Getenv("DISPLAY") == "" {
		return nil, errors.New("no X11 display")
	}
	c, err := xgb.NewConn()
	if err != nil {
		return nil, err
	}
	return &x11{c: c, root: xproto.Setup(c).DefaultScreen(c).Root}, nil
}

func (x *x11) atom(name string) xproto.Atom {
	r, err := xproto.InternAtom(x.c, false, uint16(len(name)), name).Reply()
	if err != nil {
		return 0
	}
	return r.Atom
}

func (x *x11) prop(w xproto.Window, name string) []byte {
	a := x.atom(name)
	if a == 0 {
		return nil
	}
	r, err := xproto.GetProperty(x.c, false, w, a, xproto.GetPropertyTypeAny, 0, 1<<16).Reply()
	if err != nil || r == nil {
		return nil
	}
	return r.Value
}

func u32s(b []byte) []uint32 {
	out := make([]uint32, 0, len(b)/4)
	for i := 0; i+4 <= len(b); i += 4 {
		out = append(out, uint32(b[i])|uint32(b[i+1])<<8|uint32(b[i+2])<<16|uint32(b[i+3])<<24)
	}
	return out
}

// windowsOf finds the top-level windows that belong to the given processes,
// or whose window class matches.
func (x *x11) windowsOf(pids []int, classes []string) []xproto.Window {
	pidSet := map[uint32]bool{}
	for _, p := range pids {
		pidSet[uint32(p)] = true
	}
	var out []xproto.Window
	for _, id := range u32s(x.prop(x.root, "_NET_CLIENT_LIST")) {
		w := xproto.Window(id)
		match := false
		if p := u32s(x.prop(w, "_NET_WM_PID")); len(p) == 1 && pidSet[p[0]] {
			match = true
		}
		if !match {
			for _, part := range bytes.Split(x.prop(w, "WM_CLASS"), []byte{0}) {
				cl := strings.ToLower(string(part))
				for _, want := range classes {
					if cl != "" && cl == want {
						match = true
					}
				}
			}
		}
		if match {
			out = append(out, w)
		}
	}
	return out
}

func (x *x11) send(w xproto.Window, msgType string, data [5]uint32) {
	ev := xproto.ClientMessageEvent{
		Format: 32,
		Window: w,
		Type:   x.atom(msgType),
		Data:   xproto.ClientMessageDataUnionData32New(data[:]),
	}
	mask := uint32(xproto.EventMaskSubstructureRedirect | xproto.EventMaskSubstructureNotify)
	xproto.SendEvent(x.c, false, x.root, mask, string(ev.Bytes()))
}

func x11CloseWindows(pids []int, classes []string) (int, error) {
	x, err := openX11()
	if err != nil {
		return 0, err
	}
	defer x.c.Close()
	ws := x.windowsOf(pids, classes)
	for _, w := range ws {
		// Source 2 = a pager or taskbar acting for the user.
		x.send(w, "_NET_CLOSE_WINDOW", [5]uint32{0, 2, 0, 0, 0})
	}
	x.c.Sync()
	return len(ws), nil
}

func x11RaiseWindow(pids []int, classes []string) (int, error) {
	x, err := openX11()
	if err != nil {
		return 0, err
	}
	defer x.c.Close()
	ws := x.windowsOf(pids, classes)
	if len(ws) == 0 {
		return 0, nil
	}
	// The first window in the list is normally the main window.
	x.send(ws[0], "_NET_ACTIVE_WINDOW", [5]uint32{2, 0, 0, 0, 0})
	x.c.Sync()
	return 1, nil
}

// isMinimized reports whether the window manager shows the window as
// minimized (EWMH _NET_WM_STATE_HIDDEN).
func (x *x11) isMinimized(w xproto.Window) bool {
	hidden := uint32(x.atom("_NET_WM_STATE_HIDDEN"))
	for _, s := range u32s(x.prop(w, "_NET_WM_STATE")) {
		if s == hidden {
			return true
		}
	}
	return false
}

// x11MinimizeOrRestore works like the program's button in the panel: if any
// of its windows can be seen, all of them are minimized; if all of them are
// minimized, they are restored, with the main window on top. It returns
// "minimized" or "restored" and the number of windows found.
func x11MinimizeOrRestore(pids []int, classes []string) (string, int, error) {
	x, err := openX11()
	if err != nil {
		return "", 0, err
	}
	defer x.c.Close()
	ws := x.windowsOf(pids, classes)
	if len(ws) == 0 {
		return "", 0, nil
	}
	anyShown := false
	for _, w := range ws {
		if !x.isMinimized(w) {
			anyShown = true
		}
	}
	if anyShown {
		for _, w := range ws {
			// ICCCM WM_CHANGE_STATE with IconicState (3): the standard
			// request to minimize a window.
			x.send(w, "WM_CHANGE_STATE", [5]uint32{3, 0, 0, 0, 0})
		}
		x.c.Sync()
		return "minimized", len(ws), nil
	}
	// Restore the other windows first so the main window ends up on top.
	for i := len(ws) - 1; i >= 0; i-- {
		x.send(ws[i], "_NET_ACTIVE_WINDOW", [5]uint32{2, 0, 0, 0, 0})
	}
	x.c.Sync()
	return "restored", len(ws), nil
}

// x11AllMinimized reports whether the program has windows and all of them
// are minimized (used by the tests).
func x11AllMinimized(pids []int, classes []string) (bool, error) {
	x, err := openX11()
	if err != nil {
		return false, err
	}
	defer x.c.Close()
	ws := x.windowsOf(pids, classes)
	if len(ws) == 0 {
		return false, nil
	}
	for _, w := range ws {
		if !x.isMinimized(w) {
			return false, nil
		}
	}
	return true, nil
}
