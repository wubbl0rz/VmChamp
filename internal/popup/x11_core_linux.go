package popup

import (
	"errors"
	"fmt"
	"image"
	"math/bits"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
	"golang.org/x/image/font"
)

// corePainter draws with the core protocol only, for a display that
// hides RENDER (ssh -X makes the client untrusted, and the SECURITY
// extension hides RENDER from it). Without alpha on the display, each
// glyph and each corner is blended here with the colour it lies on and
// sent once as a small pixmap per colour pair; text is a CopyArea per
// glyph (28 bytes).
type corePainter struct {
	c     *xgb.Conn
	win   xproto.Window
	gc    xproto.Gcontext
	depth byte
	fg    uint32 // the GC's foreground, as a colour; 1<<31: unset
	pix   pixelFormat

	glyphs  map[glyphKey]glyph
	tiles   map[tileKey]tile
	corners map[cornerKey]xproto.Pixmap
}

type glyphKey struct {
	f font.Face
	r rune
}

type tileKey struct {
	f      font.Face
	r      rune
	fg, bg uint32
}

type tile struct {
	pm xproto.Pixmap // 0: nothing to draw (a space)
	g  glyph
}

type cornerKey struct {
	rad    int
	fg, bg uint32
}

// pixelFormat turns a colour into the bytes of a pixel of the window's
// visual (TrueColor or DirectColor).
type pixelFormat struct {
	masks [3]uint32 // red, green, blue
	bpp   int       // bits per pixel: 16, 24 or 32
	pad   int       // scanline pad, bits
	msb   bool      // image byte order
}

func newCorePainter(c *xgb.Conn, win xproto.Window, setup *xproto.SetupInfo, s *xproto.ScreenInfo) (painter, error) {
	p := &corePainter{c: c, win: win, depth: s.RootDepth, fg: 1 << 31,
		glyphs: map[glyphKey]glyph{}, tiles: map[tileKey]tile{}, corners: map[cornerKey]xproto.Pixmap{}}
	var vis *xproto.VisualInfo
	for _, d := range s.AllowedDepths {
		for i, v := range d.Visuals {
			if v.VisualId == s.RootVisual {
				vis = &d.Visuals[i]
			}
		}
	}
	if vis == nil || (vis.Class != xproto.VisualClassTrueColor && vis.Class != xproto.VisualClassDirectColor) {
		return nil, errors.New("the X display's visual has no true colour (and no RENDER)")
	}
	p.pix.masks = [3]uint32{vis.RedMask, vis.GreenMask, vis.BlueMask}
	for _, f := range setup.PixmapFormats {
		if f.Depth == s.RootDepth {
			p.pix.bpp, p.pix.pad = int(f.BitsPerPixel), int(f.ScanlinePad)
		}
	}
	if p.pix.bpp != 16 && p.pix.bpp != 24 && p.pix.bpp != 32 {
		return nil, fmt.Errorf("the X display has %d bits per pixel (and no RENDER)", p.pix.bpp)
	}
	p.pix.msb = setup.ImageByteOrder == xproto.ImageOrderMSBFirst
	var err error
	if p.gc, err = xproto.NewGcontextId(c); err != nil {
		return nil, err
	}
	// No GraphicsExpose or NoExpose for each CopyArea.
	xproto.CreateGC(c, p.gc, xproto.Drawable(win), xproto.GcGraphicsExposures, []uint32{0})
	return p, nil
}

// value is col (0xRRGGBB) as a pixel value.
func (f pixelFormat) value(col uint32) uint32 {
	var v uint32
	for i, m := range f.masks {
		c := col >> (16 - 8*i) & 0xff
		width := bits.OnesCount32(m)
		shift := bits.TrailingZeros32(m)
		v |= (c*(1<<width-1) + 127) / 255 << shift
	}
	return v
}

// image is the ZPixmap data of w×h pixels, colour at(x, y).
func (f pixelFormat) image(w, h int, at func(x, y int) uint32) []byte {
	bpp := f.bpp / 8
	stride := (w*f.bpp + f.pad - 1) / f.pad * f.pad / 8
	data := make([]byte, stride*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			v := f.value(at(x, y))
			o := y*stride + x*bpp
			for k := 0; k < bpp; k++ {
				sh := 8 * k
				if f.msb {
					sh = 8 * (bpp - 1 - k)
				}
				data[o+k] = byte(v >> sh)
			}
		}
	}
	return data
}

// blend is fg over bg with alpha a.
func blend(fg, bg uint32, a byte) uint32 {
	var out uint32
	for sh := 0; sh <= 16; sh += 8 {
		f, b := fg>>sh&0xff, bg>>sh&0xff
		out |= (f*uint32(a) + b*(255-uint32(a)) + 127) / 255 << sh
	}
	return out
}

func (p *corePainter) setFG(col uint32) {
	if p.fg != col {
		p.fg = col
		xproto.ChangeGC(p.c, p.gc, xproto.GcForeground, []uint32{p.pix.value(col)})
	}
}

func (p *corePainter) fill(col uint32, rs ...image.Rectangle) {
	if xs := xrects(rs); len(xs) > 0 {
		p.setFG(col)
		xproto.PolyFillRectangle(p.c, xproto.Drawable(p.win), p.gc, xs)
	}
}

// pixmap sends a w×h pixmap of colours at(x, y).
func (p *corePainter) pixmap(w, h int, at func(x, y int) uint32) xproto.Pixmap {
	pm, err := xproto.NewPixmapId(p.c)
	if err != nil {
		return 0
	}
	xproto.CreatePixmap(p.c, p.depth, pm, xproto.Drawable(p.win), uint16(w), uint16(h))
	xproto.PutImage(p.c, xproto.ImageFormatZPixmap, xproto.Drawable(pm), p.gc, uint16(w), uint16(h), 0, 0, 0, p.depth, p.pix.image(w, h, at))
	return pm
}

func (p *corePainter) roundRect(col, bg uint32, r image.Rectangle, rad int) {
	parts, rad := roundParts(r, rad)
	p.fill(col, parts...)
	if rad == 0 {
		return
	}
	k := cornerKey{rad, col, bg}
	pm, ok := p.corners[k]
	if !ok {
		alpha, d := disc(rad), 2*rad
		pm = p.pixmap(d, d, func(x, y int) uint32 { return blend(col, bg, alpha[y*d+x]) })
		p.corners[k] = pm
	}
	for _, c := range corners(r, rad) {
		xproto.CopyArea(p.c, xproto.Drawable(pm), xproto.Drawable(p.win), p.gc,
			int16(c[0].X), int16(c[0].Y), int16(c[1].X), int16(c[1].Y), uint16(rad), uint16(rad))
	}
}

// tile is rune r of f in colour fg on bg, sent once.
func (p *corePainter) tile(f font.Face, r rune, fg, bg uint32) tile {
	k := tileKey{f, r, fg, bg}
	if t, ok := p.tiles[k]; ok {
		return t
	}
	gk := glyphKey{f, r}
	g, ok := p.glyphs[gk]
	if !ok {
		g = rasterise(f, r)
		p.glyphs[gk] = g
	}
	t := tile{g: g}
	if g.Alpha != nil {
		t.pm = p.pixmap(g.W, g.H, func(x, y int) uint32 { return blend(fg, bg, g.Alpha[y*g.W+x]) })
	}
	p.tiles[k] = t
	return t
}

func (p *corePainter) prepare(t text) {
	for _, r := range t.S {
		p.tile(t.Face, r, t.Colour, t.BG)
	}
}

func (p *corePainter) text(t text) {
	x := t.X
	for _, r := range t.S {
		tl := p.tile(t.Face, r, t.Colour, t.BG)
		if tl.pm != 0 {
			xproto.CopyArea(p.c, xproto.Drawable(tl.pm), xproto.Drawable(p.win), p.gc,
				0, 0, int16(x+tl.g.X), int16(t.Y+tl.g.Y), uint16(tl.g.W), uint16(tl.g.H))
		}
		x += tl.g.Adv
	}
}
