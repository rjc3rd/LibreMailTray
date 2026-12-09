package main

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
	"golang.org/x/image/vector"
)

// The icons are drawn in code, so the app ships no image files and every
// size stays sharp. The envelope is our own drawing; the badge carries the
// number of new messages.

var (
	colEnvelope     = color.RGBA{0x2f, 0x7d, 0xe1, 0xff} // blue: nothing new
	colEnvelopeIdle = color.RGBA{0x8a, 0x90, 0x99, 0xff} // grey: no account watched
	colFlap         = color.RGBA{0xff, 0xff, 0xff, 0xff}
	colWarn         = color.RGBA{0xf2, 0xa1, 0x1f, 0xff} // amber: a problem
	colWarnText     = color.RGBA{0x2a, 0x1a, 0x00, 0xff}
	colStopped      = color.RGBA{0xd9, 0x30, 0x25, 0xff} // red "!": stopped trying, needs you
	colRing         = color.RGBA{0xff, 0xff, 0xff, 0xff}
)

type iconKind int

const (
	iconNormal iconKind = iota
	iconNoAccounts
)

// renderIcon draws the tray icon at size×size pixels. count > 0 adds the
// count badge in the upper left corner, in the desktop's badge color, where
// the panel puts its own badges. warn adds the warning badge in the lower
// right corner: amber while Libre Mail Tray is still trying, red once it has
// stopped trying for an account. Both can show at once.
func renderIcon(size int, kind iconKind, count int, warn, stopped bool, cc badgeColors) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, size, size))
	s := float32(size) / 64
	body := colEnvelope
	if kind == iconNoAccounts {
		body = colEnvelopeIdle
	}
	// The envelope fills the icon when there is no badge, and moves away
	// from the corner a badge takes.
	x0, y0, x1, y1 := float32(4), float32(12), float32(60), float32(52)
	switch {
	case count > 0 && warn:
		x0, y0, x1, y1 = 9, 19, 57, 52
	case count > 0:
		x0, y0, x1, y1 = 12, 21, 63, 59
	case warn:
		x0, y0, x1, y1 = 1, 5, 52, 43
	}
	fillRoundRect(img, x0*s, y0*s, x1*s, y1*s, 6*s, body)
	// The flap: two white strokes from the top corners to the middle.
	mx, my := (x0+x1)/2, y0+(y1-y0)*0.55
	w := 4.2 * s
	strokeLine(img, (x0+5)*s, (y0+6)*s, mx*s, my*s, w, colFlap)
	strokeLine(img, (x1-5)*s, (y0+6)*s, mx*s, my*s, w, colFlap)

	if count > 0 {
		text := fmt.Sprint(count)
		if count > 99 {
			text = "99+"
		}
		drawBadge(img, s, text, cc.bg, cc.fg, true)
	}
	if warn && stopped {
		drawBadge(img, s, "!", colStopped, colFlap, false)
	} else if warn {
		drawBadge(img, s, "!", colWarn, colWarnText, false)
	}
	return img
}

// drawBadge draws a round (or, for longer numbers, pill-shaped) badge with a
// white ring around it, in the upper left or the lower right corner.
func drawBadge(img *image.RGBA, s float32, text string, bg, fg color.Color, upperLeft bool) {
	size := float32(img.Bounds().Dx())
	r := 15 * s
	face := badgeFace(float64(23 * s))
	tw := float32(font.MeasureString(face, text).Ceil())
	width := float32(math.Max(float64(2*r), float64(tw+14*s)))
	cx1 := size - 1*s
	cx0 := cx1 - width
	cy1 := size - 1*s
	cy0 := cy1 - 2*r
	if upperLeft {
		cx0, cy0 = 1*s, 1*s
		cx1, cy1 = cx0+width, cy0+2*r
	}
	ring := 2.5 * s
	fillRoundRect(img, cx0-ring, cy0-ring, cx1+ring, cy1+ring, r+ring, colRing)
	fillRoundRect(img, cx0, cy0, cx1, cy1, r, bg)
	m := face.Metrics()
	textH := float32(m.Ascent.Ceil())
	d := &font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(fg),
		Face: face,
		Dot: fixed.Point26_6{
			X: fixed.I(int(cx0 + (width-tw)/2 + 0.5)),
			Y: fixed.I(int(cy0 + r + textH*0.36 + 0.5 + 0.0*s)),
		},
	}
	d.DrawString(text)
}

var fontCache = map[int]font.Face{}

func badgeFace(px float64) font.Face {
	key := int(px * 10)
	if f, ok := fontCache[key]; ok {
		return f
	}
	f, err := opentype.Parse(gobold.TTF)
	if err != nil {
		panic(err)
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: px, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		panic(err)
	}
	fontCache[key] = face
	return face
}

func fill(img *image.RGBA, r *vector.Rasterizer, c color.Color) {
	r.Draw(img, img.Bounds(), image.NewUniform(c), image.Point{})
}

func fillRoundRect(img *image.RGBA, x0, y0, x1, y1, rad float32, c color.Color) {
	b := img.Bounds()
	r := vector.NewRasterizer(b.Dx(), b.Dy())
	if rad*2 > x1-x0 {
		rad = (x1 - x0) / 2
	}
	if rad*2 > y1-y0 {
		rad = (y1 - y0) / 2
	}
	k := rad * 0.5523 // cubic curves that match a quarter circle
	r.MoveTo(x0+rad, y0)
	r.LineTo(x1-rad, y0)
	r.CubeTo(x1-rad+k, y0, x1, y0+rad-k, x1, y0+rad)
	r.LineTo(x1, y1-rad)
	r.CubeTo(x1, y1-rad+k, x1-rad+k, y1, x1-rad, y1)
	r.LineTo(x0+rad, y1)
	r.CubeTo(x0+rad-k, y1, x0, y1-rad+k, x0, y1-rad)
	r.LineTo(x0, y0+rad)
	r.CubeTo(x0, y0+rad-k, x0+rad-k, y0, x0+rad, y0)
	r.ClosePath()
	fill(img, r, c)
}

// strokeLine draws a thick line with rounded ends.
func strokeLine(img *image.RGBA, ax, ay, bx, by, width float32, c color.Color) {
	b := img.Bounds()
	r := vector.NewRasterizer(b.Dx(), b.Dy())
	dx, dy := bx-ax, by-ay
	l := float32(math.Hypot(float64(dx), float64(dy)))
	if l == 0 {
		return
	}
	nx, ny := -dy/l*width/2, dx/l*width/2
	r.MoveTo(ax+nx, ay+ny)
	r.LineTo(bx+nx, by+ny)
	r.LineTo(bx-nx, by-ny)
	r.LineTo(ax-nx, ay-ny)
	r.ClosePath()
	fill(img, r, c)
	dot(img, ax, ay, width/2, c)
	dot(img, bx, by, width/2, c)
}

func dot(img *image.RGBA, cx, cy, rad float32, c color.Color) {
	fillRoundRect(img, cx-rad, cy-rad, cx+rad, cy+rad, rad, c)
}

func iconPNG(size int, kind iconKind, count int, warn, stopped bool, cc badgeColors) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, renderIcon(size, kind, count, warn, stopped, cc))
	return buf.Bytes()
}

// appIconPNG is the icon for the application menu and notifications.
func appIconPNG(size int) []byte { return iconPNG(size, iconNormal, 0, false, false, badgeColors{}) }
