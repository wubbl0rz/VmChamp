package main

import (
	"bytes"
	"testing"
)

// The desktop's own wallpaper is a small JPEG (the public repo keeps
// images small), and a host file keeps its kind's ending in the machine.
func TestDesktopWallpaper(t *testing.T) {
	if !bytes.HasPrefix(desktopWallpaper, []byte{0xff, 0xd8, 0xff}) || len(desktopWallpaper) > 200<<10 {
		t.Errorf("embedded wallpaper: %d bytes, JPEG %v", len(desktopWallpaper), bytes.HasPrefix(desktopWallpaper, []byte{0xff, 0xd8}))
	}
	for name, want := range map[string]string{"a.JPG": ".jpg", "b.jpeg": ".jpg", "c.png": ".png", "d": ".png"} {
		if got := wallpaperExt(name); got != want {
			t.Errorf("wallpaperExt(%q) = %q, want %q", name, got, want)
		}
	}
}
