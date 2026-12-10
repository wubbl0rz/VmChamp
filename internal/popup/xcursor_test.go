package popup

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// xcursorFile is an Xcursor file with one image per size, each filled
// with its size as the pixel, the hot spot at 1, 2.
func xcursorFile(sizes ...int) []byte {
	le := binary.LittleEndian
	b := le.AppendUint32([]byte("Xcur"), 16)
	b = le.AppendUint32(b, 0x10000)
	b = le.AppendUint32(b, uint32(len(sizes)))
	pos := 16 + 12*len(sizes)
	for _, s := range sizes {
		b = le.AppendUint32(b, 0xfffd0002)
		b = le.AppendUint32(b, uint32(s))
		b = le.AppendUint32(b, uint32(pos))
		pos += 36 + 4*s*s
	}
	for _, s := range sizes {
		for _, v := range []uint32{36, 0xfffd0002, uint32(s), 1, uint32(s), uint32(s), 1, 2, 0} {
			b = le.AppendUint32(b, v)
		}
		for range s * s {
			b = le.AppendUint32(b, uint32(s))
		}
	}
	return b
}

func TestParseXcursor(t *testing.T) {
	f := xcursorFile(24, 32, 48)
	for _, tc := range []struct{ want, got int }{{24, 16}, {24, 26}, {32, 30}, {48, 64}} {
		img, err := parseXcursor(f, tc.got)
		if err != nil || img.W != tc.want || img.H != tc.want || img.XHot != 1 || img.YHot != 2 || img.Pix[0] != uint32(tc.want) {
			t.Errorf("size %d: %+v %v, want the %d one", tc.got, img, err, tc.want)
		}
	}
	for name, b := range map[string][]byte{
		"empty":     nil,
		"magic":     append([]byte("Xcux"), f[4:]...),
		"truncated": f[:len(f)-1],
		"no image":  xcursorFile(),
	} {
		// 48: the image cut short.
		if img, err := parseXcursor(b, 48); err == nil {
			t.Errorf("%s: taken as %dx%d", name, img.W, img.H)
		}
	}
	// A side over the limit.
	big := xcursorFile(maxCursorSide + 1)
	if _, err := parseXcursor(big, 24); err == nil {
		t.Error("a cursor too big taken")
	}
}

// The theme, the themes it inherits (a loop ends), else "default"; in
// each, the first of the names; the first folder of the path first.
func TestThemeCursor(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	put := func(dir, theme, file string, data []byte) {
		p := filepath.Join(dir, theme, file)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	put(a, "mine", "index.theme", []byte("[Icon Theme]\nName=Mine\nInherits = loop, base\n"))
	put(a, "loop", "index.theme", []byte("[Icon Theme]\nInherits=mine\n"))
	put(b, "base", "cursors/text", xcursorFile(32))
	put(b, "default", "cursors/xterm", xcursorFile(48))
	path := []string{a, b}
	if img := themeCursor("mine", textCursorNames, 32, path); img == nil || img.W != 32 {
		t.Errorf("inherited: %+v", img)
	}
	if img := themeCursor("none", textCursorNames, 32, path); img == nil || img.W != 48 {
		t.Errorf("default: %+v", img)
	}
	if img := themeCursor("../../etc", textCursorNames, 32, path); img == nil || img.W != 48 {
		t.Errorf("a theme name with a path: %+v", img)
	}
	if img := themeCursor("mine", textCursorNames, 32, []string{a}); img != nil {
		t.Errorf("found where there is none: %+v", img)
	}
	if p := cursorPath(func(k string) string { return map[string]string{"HOME": "/h"}[k] }); p[0] != "/h/.local/share/icons" || p[1] != "/h/.icons" {
		t.Errorf("path %q", p)
	}
	if p := cursorPath(func(k string) string { return map[string]string{"XCURSOR_PATH": "/x:/y"}[k] }); len(p) != 2 || p[1] != "/y" {
		t.Errorf("XCURSOR_PATH: %q", p)
	}
}

// The own I-beam: black in the middle (the hot spot), a white rim,
// clear in the corners; premultiplied.
func TestIbeam(t *testing.T) {
	for _, size := range []int{24, 48} {
		img := ibeam(size)
		if img.W != size || img.XHot != size/2 || img.YHot != size/2 {
			t.Fatalf("%d: %dx%d hot %d,%d", size, img.W, img.H, img.XHot, img.YHot)
		}
		if p := img.Pix[img.YHot*size+img.XHot]; p != 0xff000000 {
			t.Errorf("%d: middle %#x", size, p)
		}
		if p := img.Pix[0]; p != 0 {
			t.Errorf("%d: corner %#x", size, p)
		}
		white := false
		for _, p := range img.Pix {
			if p == 0xffffffff {
				white = true
			}
			if p&0xff > p>>24 {
				t.Fatalf("%d: %#x is not premultiplied", size, p)
			}
		}
		if !white {
			t.Errorf("%d: no white rim", size)
		}
	}
}
