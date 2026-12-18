package engine

import (
	"bytes"
	"crypto/sha256"
	"debug/macho"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// viewerAppPlist is the Info.plist of viewerApp's app. What counts is
// NSHighResolutionCapable, as in TigerVNC's own app: its viewer sizes the
// window in points but draws in pixels, so on a Retina display the desktop
// fills a quarter of the window. With false, macOS gives it a display of
// one pixel per point and scales that up. macOS reads the key only from an
// app's Info.plist, not from one linked into the program.
const viewerAppPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleExecutable</key>
	<string>vncviewer</string>
	<key>CFBundleIdentifier</key>
	<string>vmchamp.vncviewer</string>
	<key>CFBundleName</key>
	<string>TigerVNC</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>NSHighResolutionCapable</key>
	<false/>
</dict>
</plist>
`

const viewerAppName = "TigerVNC.app"

// hostViewer is the vncviewer to run for the host's one at path: on macOS
// a copy in an app of its own (viewerApp).
func hostViewer(path string) (string, error) {
	base, err := viewerBase()
	if err != nil {
		return "", err
	}
	return viewerApp(base, path)
}

// signApp signs app ad hoc: the program's own signature does not cover the
// app's Info.plist. codesign is part of macOS. Tests replace it.
var signApp = func(app string) error {
	out, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", app).CombinedOutput()
	if err != nil {
		return fmt.Errorf("codesign: %w: %s", err, bytes.TrimSpace(out))
	}
	return nil
}

// viewerApp returns the vncviewer to run for macOS's bare one at path
// (Homebrew's): a copy of it in an app with viewerAppPlist, made once in
// base and named by its content, so an updated viewer gets a new app and
// the old one is pruned. A viewer that is in an app already, or that is no
// program a copy of which would run, is returned as it is.
func viewerApp(base, path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return path, err
	}
	if strings.HasSuffix(filepath.Dir(real), ".app/Contents/MacOS") {
		return real, nil
	}
	bin, err := os.ReadFile(real)
	if err != nil {
		return path, err
	}
	if !movable(bin) {
		return path, nil
	}
	h := sha256.New()
	h.Write([]byte(viewerAppPlist))
	h.Write(bin)
	id := hex.EncodeToString(h.Sum(nil))[:12]
	// The lock is held until exit, so no run removes this app under us.
	dir, _, err := useVersion(base, id, func(tmp string) error {
		app := filepath.Join(tmp, viewerAppName)
		macos := filepath.Join(app, "Contents", "MacOS")
		if err := os.MkdirAll(macos, 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(app, "Contents", "Info.plist"), []byte(viewerAppPlist), 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(macos, viewerBin), bin, 0o755); err != nil {
			return err
		}
		return signApp(app)
	})
	if err != nil {
		if u := errors.Unwrap(err); u != nil {
			err = u // useVersion says "vm assets: …"
		}
		return path, err
	}
	return filepath.Join(dir, viewerAppName, "Contents", "MacOS", viewerBin), nil
}

// movable reports whether bin is a Mach-O program that finds its libraries
// from another folder too: none by a path relative to itself (@rpath,
// @loader_path, @executable_path). A script or a universal binary is not.
func movable(bin []byte) bool {
	f, err := macho.NewFile(bytes.NewReader(bin))
	if err != nil {
		return false
	}
	libs, err := f.ImportedLibraries()
	if err != nil {
		return false
	}
	for _, l := range libs {
		if strings.HasPrefix(l, "@") {
			return false
		}
	}
	return true
}
