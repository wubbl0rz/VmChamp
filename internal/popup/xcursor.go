package popup

import (
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
)

// cursorImage is a cursor as ARGB pixels, premultiplied (Xcursor's and
// RENDER's form), with its hot spot.
type cursorImage struct {
	W, H, XHot, YHot int
	Pix              []uint32
}

// maxCursorSide bounds a cursor's side, maxCursorFile the bytes read of
// a cursor file.
const (
	maxCursorSide = 256
	maxCursorFile = 4 << 20
)

// textCursorNames are the names of the text cursor in cursor themes.
var textCursorNames = []string{"xterm", "text", "ibeam"}

// cursorPath is where cursor themes are, as libXcursor looks:
// XCURSOR_PATH, else the user's and the system's icon folders.
func cursorPath(getenv func(string) string) []string {
	if p := getenv("XCURSOR_PATH"); p != "" {
		return filepath.SplitList(p)
	}
	var dirs []string
	if home := getenv("HOME"); home != "" {
		data := getenv("XDG_DATA_HOME")
		if data == "" {
			data = filepath.Join(home, ".local", "share")
		}
		dirs = append(dirs, filepath.Join(data, "icons"), filepath.Join(home, ".icons"))
	}
	return append(dirs, "/usr/share/icons", "/usr/share/pixmaps")
}

// themeCursor is the cursor of one of names in theme (or a theme it
// inherits), else in the theme "default", at the image size nearest to
// size; nil if none.
func themeCursor(theme string, names []string, size int, path []string) *cursorImage {
	seen := map[string]bool{}
	var look func(theme string, depth int) *cursorImage
	look = func(theme string, depth int) *cursorImage {
		if theme == "" || seen[theme] || depth > 8 || strings.ContainsAny(theme, "/\x00") || theme == ".." {
			return nil
		}
		seen[theme] = true
		for _, dir := range path {
			for _, n := range names {
				if img := readCursorFile(filepath.Join(dir, theme, "cursors", n), size); img != nil {
					return img
				}
			}
		}
		for _, dir := range path {
			for _, in := range inherits(filepath.Join(dir, theme, "index.theme")) {
				if img := look(in, depth+1); img != nil {
					return img
				}
			}
		}
		return nil
	}
	if img := look(theme, 0); img != nil {
		return img
	}
	return look("default", 0)
}

// inherits are the themes an index.theme inherits ("Inherits=a,b").
func inherits(file string) []string {
	b, err := readLimited(file, 64<<10)
	if err != nil {
		return nil
	}
	for _, line := range strings.Split(string(b), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "Inherits"); ok {
			if v, ok = strings.CutPrefix(strings.TrimSpace(v), "="); ok {
				return strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ';' || r == ' ' || r == '\t' })
			}
		}
	}
	return nil
}

func readLimited(file string, n int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, n+1))
	if err == nil && int64(len(b)) > n {
		err = errors.New("too long")
	}
	return b, err
}

func readCursorFile(file string, size int) *cursorImage {
	b, err := readLimited(file, maxCursorFile)
	if err != nil {
		return nil
	}
	img, err := parseXcursor(b, size)
	if err != nil {
		return nil
	}
	return img
}

// parseXcursor reads an Xcursor file: of its images, the first of the
// nominal size nearest to size (an animated cursor: its first frame).
func parseXcursor(b []byte, size int) (*cursorImage, error) {
	le := binary.LittleEndian
	bad := errors.New("not an Xcursor file")
	if len(b) < 16 || string(b[:4]) != "Xcur" {
		return nil, bad
	}
	hdr, ntoc := int(le.Uint32(b[4:])), int(le.Uint32(b[12:]))
	if hdr < 16 || ntoc > 0x10000 || hdr+12*ntoc > len(b) {
		return nil, bad
	}
	const imageType = 0xfffd0002
	best, bestPos := -1, 0
	for i := range ntoc {
		e := b[hdr+12*i:]
		if le.Uint32(e) != imageType {
			continue
		}
		nominal, pos := int(le.Uint32(e[4:])), int(le.Uint32(e[8:]))
		if best < 0 || abs(nominal-size) < abs(best-size) {
			best, bestPos = nominal, pos
		}
	}
	if best < 0 || bestPos < 0 || bestPos+36 > len(b) {
		return nil, bad
	}
	c := b[bestPos:]
	if le.Uint32(c[4:]) != imageType {
		return nil, bad
	}
	w, h := int(le.Uint32(c[16:])), int(le.Uint32(c[20:]))
	xh, yh := int(le.Uint32(c[24:])), int(le.Uint32(c[28:]))
	if w < 1 || h < 1 || w > maxCursorSide || h > maxCursorSide || xh > w || yh > h || 36+4*w*h > len(c) {
		return nil, bad
	}
	img := &cursorImage{W: w, H: h, XHot: xh, YHot: yh, Pix: make([]uint32, w*h)}
	for i := range img.Pix {
		img.Pix[i] = le.Uint32(c[36+4*i:])
	}
	return img, nil
}

func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// ibeam is the window's own text cursor, size pixels square: a black
// I-beam with a white rim, antialiased, the hot spot at its middle.
func ibeam(size int) *cursorImage {
	size = max(16, min(size, maxCursorSide))
	s := float64(size) / 24
	cx, cy := float64(size)/2, float64(size)/2
	// The beam's parts, at 24 pixels: the stem, the serifs.
	type rect struct{ x0, y0, x1, y1 float64 }
	parts := []rect{
		{cx - 1*s, cy - 8*s, cx + 1*s, cy + 8*s},
		{cx - 3*s, cy - 9*s, cx + 3*s, cy - 7*s},
		{cx - 3*s, cy + 7*s, cx + 3*s, cy + 9*s},
	}
	rim := math.Max(1, s)
	in := func(x, y, grow float64) bool {
		for _, p := range parts {
			if x >= p.x0-grow && x < p.x1+grow && y >= p.y0-grow && y < p.y1+grow {
				return true
			}
		}
		return false
	}
	img := &cursorImage{W: size, H: size, XHot: size / 2, YHot: size / 2, Pix: make([]uint32, size*size)}
	const ss = 4
	for y := range size {
		for x := range size {
			black, all := 0, 0
			for sy := range ss {
				for sx := range ss {
					px, py := float64(x)+(float64(sx)+0.5)/ss, float64(y)+(float64(sy)+0.5)/ss
					switch {
					case in(px, py, 0):
						black++
						all++
					case in(px, py, rim):
						all++
					}
				}
			}
			a := uint32(all * 255 / (ss * ss))
			white := uint32((all - black) * 255 / (ss * ss))
			img.Pix[y*size+x] = a<<24 | white<<16 | white<<8 | white
		}
	}
	return img
}
