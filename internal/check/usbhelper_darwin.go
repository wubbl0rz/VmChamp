package check

import (
	"bytes"
	"crypto/sha256"
	"io"
	"os"
	"path/filepath"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/usb"
)

// helperNow is what the Mac has of the USB helper.
func helperNow() helperFacts {
	f := helperFacts{Installed: usb.HelperInstalled()}
	if !f.Installed {
		return f
	}
	f.Unused = len(settings.SavedDeviceSpecs()) == 0
	if k, _, _, err := engine.LookKrunTool(); err == nil {
		f.Current = sameFile(filepath.Join(filepath.Dir(k), "vmchamp-usbd"), usb.HelperBin)
	}
	return f
}

func sameFile(a, b string) bool {
	sum := func(p string) []byte {
		fh, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer fh.Close()
		h := sha256.New()
		if _, err := io.Copy(h, fh); err != nil {
			return nil
		}
		return h.Sum(nil)
	}
	x, y := sum(a), sum(b)
	return x != nil && bytes.Equal(x, y)
}
