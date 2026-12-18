package engine

import "testing"

// On macOS the engine VM writes root's files as the host user: no
// rootful note there; on Linux it stays.
func TestRootfulNoteOS(t *testing.T) {
	defer func(os string) { hostOS = os }(hostOS)
	for goos, want := range map[string]bool{"linux": true, "darwin": false} {
		hostOS = goos
		for _, k := range []engineKind{{}, {podman: true}} {
			if got := rootfulNote(k) != ""; got != want {
				t.Errorf("%s %+v: note %v, want %v", goos, k, got, want)
			}
		}
		if n := rootfulNote(engineKind{rootless: true}); n != "" {
			t.Errorf("%s rootless: %q", goos, n)
		}
	}
}
