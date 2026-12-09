package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Set ICON_OUT to a folder to look at the icons.
func TestRenderIcons(t *testing.T) {
	out := os.Getenv("ICON_OUT")
	cases := []struct {
		name  string
		kind  iconKind
		count int
		warn  bool
		stop  bool
	}{{"plain", iconNormal, 0, false, false}, {"none", iconNoAccounts, 0, false, false}, {"one", iconNormal, 1, false, false},
		{"five", iconNormal, 5, false, false}, {"fourteen", iconNormal, 14, false, false}, {"many", iconNormal, 250, false, false},
		{"warn", iconNormal, 0, true, false}, {"stopped", iconNormal, 0, true, true},
		{"three-and-warn", iconNormal, 3, true, false}, {"three-and-stopped", iconNormal, 3, true, true},
		{"many-and-stopped", iconNormal, 250, true, true}}
	for _, c := range cases {
		for _, size := range []int{22, 64} {
			b := iconPNG(size, c.kind, c.count, c.warn, c.stop, currentCountColor())
			if len(b) < 50 {
				t.Fatalf("%s: empty icon", c.name)
			}
			if out != "" {
				_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("%s-%d.png", c.name, size)), b, 0o644)
			}
		}
	}
}

// With ICON_OUT set, also draws the count in a few theme colors.
func TestRenderThemeColors(t *testing.T) {
	out := os.Getenv("ICON_OUT")
	if out == "" {
		t.Skip("set ICON_OUT to look at them")
	}
	for name, hex := range map[string]string{"blue": "#0c75de", "pink": "#e54980", "grey": "#242424", "sand": "#c8ac69", "red": "#e53935"} {
		bg, _ := parseCSSColor(hex)
		cc := badgeColors{bg, textOn(bg)}
		for _, c := range []struct {
			n    string
			k    int
			w, s bool
		}{{"count", 3, false, false}, {"both", 3, true, true}} {
			for _, size := range []int{22, 64} {
				_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("theme-%s-%s-%d.png", name, c.n, size)), iconPNG(size, iconNormal, c.k, c.w, c.s, cc), 0o644)
			}
		}
	}
}
