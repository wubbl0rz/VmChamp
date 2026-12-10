package popup

import (
	"image"

	"github.com/jezek/xgb"
	"github.com/jezek/xgb/render"
	"github.com/jezek/xgb/xproto"
	"golang.org/x/image/font"
)

// renderPainter draws with XRender: glyphs and the corners' disc are
// alpha masks, sent once; text is glyph indices.
type renderPainter struct {
	c      *xgb.Conn
	win    xproto.Window
	pic    render.Picture
	a8     render.Pictformat
	gc8    xproto.Gcontext
	solids map[uint32]render.Picture
	sets   map[font.Face]*glyphset
	discs  map[int]render.Picture
}

type glyphset struct {
	id   render.Glyphset
	sent map[rune]bool
}

// newRenderPainter is nil (no error) if the display has no RENDER, or
// none it can use.
func newRenderPainter(c *xgb.Conn, win xproto.Window, s *xproto.ScreenInfo) (painter, error) {
	if err := render.Init(c); err != nil {
		return nil, nil
	}
	formats, err := render.QueryPictFormats(c).Reply()
	if err != nil {
		return nil, nil
	}
	p := &renderPainter{c: c, win: win, solids: map[uint32]render.Picture{},
		sets: map[font.Face]*glyphset{}, discs: map[int]render.Picture{}}
	var winFmt render.Pictformat
	for _, sc := range formats.Screens {
		for _, d := range sc.Depths {
			for _, v := range d.Visuals {
				if v.Visual == s.RootVisual {
					winFmt = v.Format
				}
			}
		}
	}
	for _, f := range formats.Formats {
		if f.Depth == 8 && f.Type == render.PictTypeDirect && f.Direct.AlphaMask == 0xff && f.Direct.RedMask == 0 {
			p.a8 = f.Id
		}
	}
	if winFmt == 0 || p.a8 == 0 {
		return nil, nil
	}
	if p.pic, err = render.NewPictureId(c); err != nil {
		return nil, err
	}
	render.CreatePicture(c, p.pic, xproto.Drawable(win), winFmt, 0, nil)
	return p, nil
}

func rgb(c uint32) render.Color {
	return render.Color{Red: uint16(c>>16&0xff) * 0x101, Green: uint16(c>>8&0xff) * 0x101, Blue: uint16(c&0xff) * 0x101, Alpha: 0xffff}
}

func (p *renderPainter) fill(col uint32, rs ...image.Rectangle) {
	if xs := xrects(rs); len(xs) > 0 {
		render.FillRectangles(p.c, render.PictOpOver, p.pic, rgb(col), xs)
	}
}

func (p *renderPainter) solid(col uint32) render.Picture {
	if s, ok := p.solids[col]; ok {
		return s
	}
	s, err := render.NewPictureId(p.c)
	if err != nil {
		return 0
	}
	render.CreateSolidFill(p.c, s, rgb(col))
	p.solids[col] = s
	return s
}

// disc is disc(rad) as an A8 picture.
func (p *renderPainter) disc(rad int) render.Picture {
	if d, ok := p.discs[rad]; ok {
		return d
	}
	d := 2 * rad
	stride := (d + 3) &^ 3
	alpha := disc(rad)
	data := make([]byte, stride*d)
	for y := 0; y < d; y++ {
		copy(data[y*stride:], alpha[y*d:(y+1)*d])
	}
	pm, _ := xproto.NewPixmapId(p.c)
	xproto.CreatePixmap(p.c, 8, pm, xproto.Drawable(p.win), uint16(d), uint16(d))
	if p.gc8 == 0 {
		p.gc8, _ = xproto.NewGcontextId(p.c)
		xproto.CreateGC(p.c, p.gc8, xproto.Drawable(pm), 0, nil)
	}
	xproto.PutImage(p.c, xproto.ImageFormatZPixmap, xproto.Drawable(pm), p.gc8, uint16(d), uint16(d), 0, 0, 0, 8, data)
	pic, _ := render.NewPictureId(p.c)
	render.CreatePicture(p.c, pic, xproto.Drawable(pm), p.a8, 0, nil)
	xproto.FreePixmap(p.c, pm)
	p.discs[rad] = pic
	return pic
}

func (p *renderPainter) roundRect(col, _ uint32, r image.Rectangle, rad int) {
	parts, rad := roundParts(r, rad)
	p.fill(col, parts...)
	if rad == 0 {
		return
	}
	src, mask := p.solid(col), p.disc(rad)
	for _, k := range corners(r, rad) {
		render.Composite(p.c, render.PictOpOver, src, mask, p.pic, 0, 0,
			int16(k[0].X), int16(k[0].Y), int16(k[1].X), int16(k[1].Y), uint16(rad), uint16(rad))
	}
}

// prepare sends the glyphs of t not sent yet.
func (p *renderPainter) prepare(t text) {
	p.glyphs(t.Face, t.S)
}

func (p *renderPainter) glyphs(f font.Face, s string) *glyphset {
	gs := p.sets[f]
	if gs == nil {
		id, err := render.NewGlyphsetId(p.c)
		if err != nil {
			return nil
		}
		render.CreateGlyphSet(p.c, id, p.a8)
		gs = &glyphset{id: id, sent: map[rune]bool{}}
		p.sets[f] = gs
	}
	for _, r := range s {
		if gs.sent[r] {
			continue
		}
		gs.sent[r] = true
		g := rasterise(f, r)
		info := render.Glyphinfo{XOff: int16(g.Adv)}
		var data []byte
		if g.Alpha != nil {
			stride := (g.W + 3) &^ 3
			data = make([]byte, stride*g.H)
			for y := 0; y < g.H; y++ {
				copy(data[y*stride:], g.Alpha[y*g.W:(y+1)*g.W])
			}
			info.Width, info.Height = uint16(g.W), uint16(g.H)
			info.X, info.Y = int16(-g.X), int16(-g.Y)
		}
		render.AddGlyphs(p.c, gs.id, 1, []uint32{uint32(r)}, []render.Glyphinfo{info}, data)
	}
	return gs
}

// text draws t: its glyphs by index.
func (p *renderPainter) text(t text) {
	if t.S == "" {
		return
	}
	gs := p.glyphs(t.Face, t.S)
	if gs == nil {
		return
	}
	rs := []rune(t.S)
	var cmds []byte
	for i := 0; i < len(rs); i += 254 {
		chunk := rs[i:min(i+254, len(rs))]
		el := make([]byte, 8+4*len(chunk))
		el[0] = byte(len(chunk))
		if i == 0 {
			xgb.Put16(el[4:], uint16(int16(t.X)))
			xgb.Put16(el[6:], uint16(int16(t.Y)))
		}
		for k, r := range chunk {
			xgb.Put32(el[8+4*k:], uint32(r))
		}
		cmds = append(cmds, el...)
	}
	render.CompositeGlyphs32(p.c, render.PictOpOver, p.solid(t.Colour), p.pic, 0, gs.id, 0, 0, cmds)
}
