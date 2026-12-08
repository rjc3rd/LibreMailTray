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
	}{{"plain", iconNormal, 0, false}, {"none", iconNoAccounts, 0, false}, {"one", iconNormal, 1, false},
		{"five", iconNormal, 5, false}, {"fourteen", iconNormal, 14, false}, {"many", iconNormal, 250, false},
		{"warn", iconNormal, 0, true}}
	for _, c := range cases {
		for _, size := range []int{22, 64} {
			b := iconPNG(size, c.kind, c.count, c.warn)
			if len(b) < 50 {
				t.Fatalf("%s: empty icon", c.name)
			}
			if out != "" {
				_ = os.WriteFile(filepath.Join(out, fmt.Sprintf("%s-%d.png", c.name, size)), b, 0o644)
			}
		}
	}
}
