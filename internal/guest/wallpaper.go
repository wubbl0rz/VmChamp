package guest

// The desktop's wallpaper (vmchamp internal guest wallpaper FILE): the
// picture scaled to cover the X screen, centered, set as the root
// window's background, again whenever the screen is resized. vmchamp
// does it itself, so the desktop needs no wallpaper tool of the distro's
// (feh and the like are missing in AlmaLinux 8 and 9). The X part is in
// wallpaper_linux.go.

import (
	"fmt"
	"image"
	_ "image/jpeg" // pictures: PNG or JPEG
	_ "image/png"
	"os"
)

// loadPicture is the picture in path.
func loadPicture(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}

// coverPixels is img scaled (bilinear) to cover w×h, centered and cut at
// the edges that stick out, as 32-bit pixels of a ZPixmap: 4 bytes each,
// row by row, with red, green and blue at the byte shifts rs, gs, bs
// (from the bit masks of the screen's visual and its byte order).
func coverPixels(img image.Image, w, h int, rs, gs, bs uint) []byte {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	out := make([]byte, w*h*4)
	if sw == 0 || sh == 0 || w <= 0 || h <= 0 {
		return out
	}
	// The scale that covers both sides; the rest is cut in halves.
	scale := max(float64(w)/float64(sw), float64(h)/float64(sh))
	ox := (float64(sw)*scale - float64(w)) / 2
	oy := (float64(sh)*scale - float64(h)) / 2
	at := func(x, y int) (r, g, bl float64) {
		x = min(max(x, 0), sw-1)
		y = min(max(y, 0), sh-1)
		cr, cg, cb, _ := img.At(b.Min.X+x, b.Min.Y+y).RGBA()
		return float64(cr >> 8), float64(cg >> 8), float64(cb >> 8)
	}
	for y := range h {
		fy := (float64(y)+oy+0.5)/scale - 0.5
		y0 := int(fy)
		if fy < 0 {
			y0 = -1
		}
		ty := fy - float64(y0)
		for x := range w {
			fx := (float64(x)+ox+0.5)/scale - 0.5
			x0 := int(fx)
			if fx < 0 {
				x0 = -1
			}
			tx := fx - float64(x0)
			r00, g00, b00 := at(x0, y0)
			r10, g10, b10 := at(x0+1, y0)
			r01, g01, b01 := at(x0, y0+1)
			r11, g11, b11 := at(x0+1, y0+1)
			mix := func(a, b, c, d float64) byte {
				v := (a*(1-tx)+b*tx)*(1-ty) + (c*(1-tx)+d*tx)*ty
				return byte(min(max(v+0.5, 0), 255))
			}
			i := (y*w + x) * 4
			out[i+int(rs)] = mix(r00, r10, r01, r11)
			out[i+int(gs)] = mix(g00, g10, g01, g11)
			out[i+int(bs)] = mix(b00, b10, b01, b11)
		}
	}
	return out
}

// byteShift is the byte (0-3) of a 32-bit pixel that holds the 8 bits of
// mask (0xff0000: red of a TrueColor visual), in an image with that byte
// order (lsb: least significant byte first); -1 if mask is not one whole
// byte.
func byteShift(mask uint32, lsb bool) int {
	for i := range 4 {
		if mask == 0xff<<(8*i) {
			if lsb {
				return i
			}
			return 3 - i
		}
	}
	return -1
}
