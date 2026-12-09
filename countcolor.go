package main

import (
	"fmt"
	"image/color"
	"math"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

// The color of the mail count badge follows the desktop, the way the panel's
// own badges do: on Cinnamon the badge color of the chosen Desktop theme, on
// other desktops their accent color, and otherwise this blue (the badge blue
// of Linux Mint's blue theme).
var defaultCountColor = color.RGBA{0x0c, 0x75, 0xde, 0xff}

// badgeColors is the count badge's fill and the number's color.
type badgeColors struct{ bg, fg color.RGBA }

var (
	countColorMu sync.Mutex
	countColorV  = badgeColors{defaultCountColor, textOn(defaultCountColor)}
)

func currentCountColor() badgeColors {
	countColorMu.Lock()
	defer countColorMu.Unlock()
	return countColorV
}

// setCountColor stores new badge colors and reports whether they changed.
func setCountColor(c badgeColors) bool {
	countColorMu.Lock()
	defer countColorMu.Unlock()
	if c == countColorV {
		return false
	}
	countColorV = c
	return true
}

// themeBadgeColors reads a Cinnamon theme's style sheet: the window-count
// badge of the panel's grouped window list, and the color of its number.
func themeBadgeColors(css string) (badgeColors, bool) {
	bg, ok := cssRuleColor(css, ".grouped-window-list-badge")
	if !ok {
		return badgeColors{}, false
	}
	fg, ok := cssRuleColorProp(css, ".grouped-window-list-number-label", "color")
	if !ok {
		fg = textOn(bg)
	}
	return badgeColors{bg, fg}, true
}

var cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)

// cssRuleColor finds the background color a style sheet gives to one
// selector, the way the panel reads it: the last rule wins.
func cssRuleColor(css, selector string) (color.RGBA, bool) {
	return cssRuleColorProp(css, selector, "background-color", "background")
}

func cssRuleColorProp(css, selector string, props ...string) (color.RGBA, bool) {
	css = cssComment.ReplaceAllString(css, "")
	var found color.RGBA
	ok := false
	for _, rule := range strings.Split(css, "}") {
		i := strings.Index(rule, "{")
		if i < 0 {
			continue
		}
		match := false
		for _, sel := range strings.Split(rule[:i], ",") {
			if strings.Join(strings.Fields(sel), " ") == selector {
				match = true
				break
			}
		}
		if !match {
			continue
		}
		for _, decl := range strings.Split(rule[i+1:], ";") {
			name, value, has := strings.Cut(decl, ":")
			if !has {
				continue
			}
			name = strings.ToLower(strings.TrimSpace(name))
			wanted := false
			for _, p := range props {
				wanted = wanted || name == p
			}
			if !wanted {
				continue
			}
			value = strings.TrimSpace(strings.Replace(value, "!important", "", 1))
			if c, good := parseCSSColor(value); good {
				found, ok = c, true
			}
		}
	}
	return found, ok
}

var cssRGB = regexp.MustCompile(`^rgba?\(\s*([0-9.]+)\s*,\s*([0-9.]+)\s*,\s*([0-9.]+)\s*(?:,\s*[0-9.]+%?\s*)?\)$`)

// parseCSSColor reads #rgb, #rrggbb, #rrggbbaa, rgb() and rgba(). Any
// transparency is dropped: the badge is always solid.
func parseCSSColor(v string) (color.RGBA, bool) {
	v = strings.ToLower(strings.TrimSpace(v))
	if strings.HasPrefix(v, "#") {
		h := v[1:]
		switch len(h) {
		case 3, 4:
			h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
		case 6, 8:
			h = h[:6]
		default:
			return color.RGBA{}, false
		}
		n, err := strconv.ParseUint(h, 16, 32)
		if err != nil {
			return color.RGBA{}, false
		}
		return color.RGBA{uint8(n >> 16), uint8(n >> 8), uint8(n), 0xff}, true
	}
	m := cssRGB.FindStringSubmatch(v)
	if m == nil {
		return color.RGBA{}, false
	}
	var c [3]uint8
	for i := 0; i < 3; i++ {
		f, err := strconv.ParseFloat(m[i+1], 64)
		if err != nil || f < 0 || f > 255 {
			return color.RGBA{}, false
		}
		c[i] = uint8(f + 0.5)
	}
	return color.RGBA{c[0], c[1], c[2], 0xff}, true
}

// textOn picks the number's color for a badge color when the theme names
// none: white, as panels use, unless the badge is so light (sand, light
// grey) that white would not read.
func textOn(bg color.RGBA) color.RGBA {
	lin := func(c uint8) float64 {
		f := float64(c) / 255
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	l := 0.2126*lin(bg.R) + 0.7152*lin(bg.G) + 0.0722*lin(bg.B)
	if l < 0.45 {
		return color.RGBA{0xff, 0xff, 0xff, 0xff}
	}
	return color.RGBA{0x1a, 0x1a, 0x1a, 0xff}
}

func hexColor(c color.RGBA) string { return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B) }
