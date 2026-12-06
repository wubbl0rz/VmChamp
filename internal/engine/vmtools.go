package engine

import (
	"archive/tar"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/ulikunitz/xz"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// vmAssets is the embedded vmassets-<goarch>.tar.xz (tools/qemu-static),
// nil when built without the vmassets tag.
var vmAssets []byte

// Tool sources, as VMTools says.
const (
	SourceEmbedded = "embedded"
	SourceEnv      = "env"
)

// errVMToolMissing: a helper is not there at all.
var errVMToolMissing = errors.New("not found")

// errNoBundle is VMTools of a vmchamp built without the bundle (no
// vmassets tag) and without the developers' variables.
var errNoBundle = fmt.Errorf("this vmchamp has no QEMU and virtiofsd built in (build.sh embeds them): %w", errVMToolMissing)

// VMTools is the qemu and virtiofsd the vm backend runs and qemu's -L
// dir ("" = qemu's own). In order: $VMCHAMP_QEMU, $VMCHAMP_VIRTIOFSD and
// $VMCHAMP_QEMU_DATA ("env", for developers); the embedded bundle,
// extracted once to the user cache ("embedded"). Never the host's own:
// vmchamp runs only the QEMU and virtiofsd it ships. Missing paths are
// "" and err says so.
func VMTools() (qemu, virtiofsd, dataDir, source string, err error) {
	t := vmToolsNow()
	return t.qemu, t.virtiofsd, t.data, t.source, t.err
}

// vmToolsNow is VMTools' tools, the bundle extracted, with
// vhost-device-vsock (vmTools.vsockd).
func vmToolsNow() vmTools {
	return vmToolsFrom(os.Getenv, embeddedTools)
}

// lookVMTools is VMTools without writing a file: the embedded bundle's
// paths are where it is or would be extracted, with the versions of its
// VERSIONS. For status, ls and the like; start extracts (VMTools).
func lookVMTools() vmTools {
	return vmToolsFrom(os.Getenv, embeddedLook)
}

type vmTools struct {
	qemu, virtiofsd, data, source string
	err                           error
	// vsockd is the vhost-device-vsock that network closed needs, "" for none: $VMCHAMP_VSOCKD, else the bundle's. Not the
	// host's: vmchamp's is patched (tools/qemu-static/patches), an
	// upstream one loses what the guest sends. Its absence is no err.
	vsockd string
	// Of the embedded bundle's VERSIONS, "" for a tool not from it.
	qemuVer, virtiofsdVer, vsockdVer string
	// bundled: data is the bundle's, checked by its SHA256SUMS.
	bundled bool
}

// vmToolsFrom resolves VMTools: env overrides on top of embedded.
// embedded is not called when env sets both binaries.
func vmToolsFrom(getenv func(string) string, embedded func() (vmTools, bool)) vmTools {
	t := vmToolsEnv(getenv, embedded)
	if p := getenv("VMCHAMP_VSOCKD"); p != "" {
		t.vsockd, t.vsockdVer = p, ""
	}
	return t
}

// vmToolsEnv is vmToolsFrom for qemu, virtiofsd and qemu's data.
func vmToolsEnv(getenv func(string) string, embedded func() (vmTools, bool)) vmTools {
	eq, ev, ed := getenv("VMCHAMP_QEMU"), getenv("VMCHAMP_VIRTIOFSD"), getenv("VMCHAMP_QEMU_DATA")
	var t vmTools
	if eq == "" || ev == "" {
		var ok bool
		if t, ok = embedded(); !ok {
			t = vmTools{err: errNoBundle}
		}
	}
	if eq == "" && ev == "" && ed == "" || t.err != nil && !errors.Is(t.err, errVMToolMissing) {
		return t
	}
	t.source = SourceEnv
	if eq != "" {
		t.qemu, t.data = eq, "" // its own ROMs, unless VMCHAMP_QEMU_DATA
		t.qemuVer, t.bundled = "", false
	}
	if ev != "" {
		t.virtiofsd, t.virtiofsdVer = ev, ""
	}
	if ed != "" {
		t.data, t.bundled = ed, false
	}
	if t.qemu != "" && t.virtiofsd != "" {
		t.err = nil
	}
	return t
}

// embeddedTools is the extracted bundle; false without one.
var embeddedTools = sync.OnceValues(func() (vmTools, bool) {
	if vmAssets == nil {
		return vmTools{}, false
	}
	base, err := vmAssetsBase()
	if err != nil {
		return vmTools{source: SourceEmbedded, err: err}, true
	}
	// Its lock is held until this run ends: no other run removes the
	// version while this one starts helpers from it.
	dir, _, err := useVMAssets(base, vmAssets)
	if err != nil {
		return vmTools{source: SourceEmbedded, err: err}, true
	}
	t := bundleTools(dir, readVersions(filepath.Join(dir, "VERSIONS"), vmAssets))
	if !project.IsFile(t.vsockd) {
		t.vsockd, t.vsockdVer = "", ""
	}
	return t, true
})

// embeddedLook is embeddedTools without extracting (lookVMTools).
var embeddedLook = sync.OnceValues(func() (vmTools, bool) {
	if vmAssets == nil {
		return vmTools{}, false
	}
	base, err := vmAssetsBase()
	if err != nil {
		return vmTools{source: SourceEmbedded, err: err}, true
	}
	return lookEmbedded(base, vmAssets), true
})

// lookEmbedded is the tools of bundle as extracted to base: the extracted
// copy's VERSIONS if it is there, else the bundle's own. vhost-device-vsock
// only if the bundle has it: the extracted copy, else the bundle's
// SHA256SUMS (its first file), which the extraction checks it against.
func lookEmbedded(base string, bundle []byte) vmTools {
	dir := bundleDir(base, bundle)
	t := bundleTools(dir, readVersions(filepath.Join(dir, "VERSIONS"), bundle))
	has := project.IsFile(t.vsockd)
	if fi, err := os.Stat(dir); err != nil || !fi.IsDir() {
		has = bundleLists(bundle, vsockdName)
	}
	if !has {
		t.vsockd, t.vsockdVer = "", ""
	}
	return t
}

// bundleLists tells whether the SHA256SUMS of bundle names the file name.
func bundleLists(bundle []byte, name string) bool {
	b, err := bundleFile(bundle, "SHA256SUMS")
	if err != nil {
		return false
	}
	for line := range strings.Lines(string(b)) {
		if _, n, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "  "); ok && filepath.Clean(n) == name {
			return true
		}
	}
	return false
}

func vmAssetsBase() (string, error) {
	cache, err := CacheRoot()
	if err != nil {
		return "", fmt.Errorf("vm assets: %w", err)
	}
	return filepath.Join(cache, "vmassets"), nil
}

// bundleTools is the tools in dir, the bundle's, of versions v: qemu's
// unknownVersion if v does not say (a bundle without VERSIONS).
func bundleTools(dir string, v bundleVersions) vmTools {
	if v.qemu == "" {
		v.qemu = unknownVersion
	}
	return vmTools{
		qemu: filepath.Join(dir, qemuBin), virtiofsd: filepath.Join(dir, "virtiofsd"), data: filepath.Join(dir, "share"),
		vsockd: filepath.Join(dir, vsockdName),
		source: SourceEmbedded, qemuVer: v.qemu, virtiofsdVer: v.virtiofsd, vsockdVer: v.vsockd, bundled: true,
	}
}

// bundleVersions are the versions a bundle's VERSIONS names, "" if not.
type bundleVersions struct{ qemu, virtiofsd, vsockd string }

// readVersions reads the VERSIONS file at path, else the one in bundle.
func readVersions(path string, bundle []byte) bundleVersions {
	b, err := os.ReadFile(path)
	if err != nil {
		if b, err = bundleFile(bundle, "VERSIONS"); err != nil {
			return bundleVersions{}
		}
	}
	return parseVersions(string(b))
}

// parseVersions reads VERSIONS (tools/qemu-static): "qemu 11.1.3 sha256:…",
// "virtiofsd v1.15.0 commit:…" and "vhost-device-vsock main@ff9c679
// commit:…" lines.
func parseVersions(s string) bundleVersions {
	var v bundleVersions
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "qemu":
			v.qemu = strings.TrimPrefix(f[1], "v")
		case "virtiofsd":
			v.virtiofsd = strings.TrimPrefix(f[1], "v")
		case vsockdName:
			v.vsockd = f[1]
		}
	}
	return v
}

// maxVersions bounds the VERSIONS read from a bundle.
const maxVersions = 1 << 20

// bundleFile reads the file name of tar.xz bundle, decompressing only up
// to it (VERSIONS comes second).
func bundleFile(bundle []byte, name string) ([]byte, error) {
	xr, err := xz.NewReader(bytes.NewReader(bundle))
	if err != nil {
		return nil, err
	}
	tr := tar.NewReader(xr)
	for {
		h, err := tr.Next()
		if err != nil {
			return nil, err
		}
		if filepath.Clean(h.Name) == name && h.Typeflag == tar.TypeReg {
			if h.Size > maxVersions {
				return nil, fmt.Errorf("%s: %d bytes", name, h.Size)
			}
			return io.ReadAll(tr)
		}
	}
}

// bundleDir is where bundle is extracted to in base: base/<sha256[:12]>.
func bundleDir(base string, bundle []byte) string {
	sum := sha256.Sum256(bundle)
	return filepath.Join(base, hex.EncodeToString(sum[:])[:12])
}

// untarXZ extracts the dirs and regular files of tar.xz b into dir:
// binaries (qemu-system-*, virtiofsd, vhost-device-vsock) 0755, the rest
// 0644.
func untarXZ(dir string, b []byte) error {
	xr, err := xz.NewReader(bytes.NewReader(b))
	if err != nil {
		return err
	}
	tr := tar.NewReader(xr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(h.Name)
		if name == "." {
			continue
		}
		if !filepath.IsLocal(name) {
			return fmt.Errorf("bad path %q", h.Name)
		}
		p := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(p, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			mode := os.FileMode(0o644)
			if b := filepath.Base(name); b == "virtiofsd" || b == vsockdName || strings.HasPrefix(b, "qemu-system-") {
				mode = 0o755
			}
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
			if err != nil {
				return err
			}
			_, err = io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		default:
			return fmt.Errorf("%s: not a file or dir", h.Name)
		}
	}
}

// checkSums checks every file in dir against dir/SHA256SUMS
// ("<hex>  <path>" lines), which must list all of them.
func checkSums(dir string) error {
	f, err := os.Open(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return err
	}
	defer f.Close()
	want := map[string]string{}
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		sum, name, ok := strings.Cut(sc.Text(), "  ")
		if !ok || len(sum) != 64 || !filepath.IsLocal(name) {
			return fmt.Errorf("SHA256SUMS: bad line %q", sc.Text())
		}
		want[filepath.Clean(name)] = sum
	}
	if err := sc.Err(); err != nil {
		return err
	}
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if rel == "SHA256SUMS" {
			return nil
		}
		sum, ok := want[rel]
		if !ok {
			return fmt.Errorf("%s: not in SHA256SUMS", rel)
		}
		got, err := fileSHA256(p)
		if err != nil {
			return err
		}
		if got != sum {
			return fmt.Errorf("%s: sha256 %s, SHA256SUMS says %s", rel, got, sum)
		}
		delete(want, rel)
		return nil
	})
	for name := range want {
		if err == nil {
			err = fmt.Errorf("%s: missing", name)
		}
	}
	return err
}
