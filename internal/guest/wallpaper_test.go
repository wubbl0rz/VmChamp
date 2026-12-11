package guest

import (
	"image"
	"image/color"
	"testing"
)

// A picture covers the screen: scaled by the larger factor, centered,
// cut at the sides that stick out, every pixel set in the visual's byte
// order.
func TestCoverPixels(t *testing.T) {
	// 4×1: red, green, green, blue. Covering 2×2 scales by 2 (height),
	// 8×2, cut 3 each side: the two green middle columns stay.
	img := image.NewRGBA(image.Rect(0, 0, 4, 1))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	img.Set(1, 0, color.RGBA{0, 255, 0, 255})
	img.Set(2, 0, color.RGBA{0, 255, 0, 255})
	img.Set(3, 0, color.RGBA{0, 0, 255, 255})
	// TrueColor, LSB first: blue byte 0, green 1, red 2.
	pix := coverPixels(img, 2, 2, 2, 1, 0)
	if len(pix) != 2*2*4 {
		t.Fatalf("%d bytes, want 16", len(pix))
	}
	for i := 0; i < len(pix); i += 4 {
		if pix[i] != 0 || pix[i+1] != 255 || pix[i+2] != 0 {
			t.Errorf("pixel %d: % x, want green", i/4, pix[i:i+4])
		}
	}
	// A single color stays exactly that color at any size.
	one := image.NewRGBA(image.Rect(0, 0, 3, 5))
	for x := range 3 {
		for y := range 5 {
			one.Set(x, y, color.RGBA{0x12, 0x34, 0x56, 255})
		}
	}
	pix = coverPixels(one, 7, 3, 2, 1, 0)
	for i := 0; i < len(pix); i += 4 {
		if pix[i] != 0x56 || pix[i+1] != 0x34 || pix[i+2] != 0x12 {
			t.Fatalf("pixel %d: % x, want 56 34 12", i/4, pix[i:i+4])
		}
	}
	if got := coverPixels(one, 0, 0, 2, 1, 0); len(got) != 0 {
		t.Errorf("0×0: %d bytes", len(got))
	}
}

func TestByteShift(t *testing.T) {
	for _, c := range []struct {
		mask uint32
		lsb  bool
		want int
	}{
		{0xff0000, true, 2}, {0x00ff00, true, 1}, {0x0000ff, true, 0},
		{0xff0000, false, 1}, {0x0000ff, false, 3},
		{0xf800, true, -1}, // RGB565: not whole bytes
	} {
		if got := byteShift(c.mask, c.lsb); got != c.want {
			t.Errorf("byteShift(%#x, %t) = %d, want %d", c.mask, c.lsb, got, c.want)
		}
	}
}
