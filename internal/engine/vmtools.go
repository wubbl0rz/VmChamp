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

// vmAssets is the embedded vmassets-<goarch>.tar.xz (tools/qemu-static), on
// macOS vmassets-darwin-<goarch>.tar.xz (tools/vmassets-darwin, kruntool.go);
// nil when built without the vmassets tag.
var vmAssets []byte

// Tool sources, as VMTools says.
const (
	SourceEmbedded = "embedded"
	SourceEnv      = "env"
)

// krunBin runs a vm on macOS (cmd/vmchamp-krun).
const krunBin = "vmchamp-krun"

var errVMToolMissing = errors.New("not found")

// errNoBundle: built without the vmassets tag and no developer variables set.
var errNoBundle = fmt.Errorf("this vmchamp has no QEMU and virtiofsd built in (build.sh embeds them): %w", errVMToolMissing)

// VMTools is the qemu, virtiofsd and qemu -L dir ("" = qemu's own) to run:
// $VMCHAMP_QEMU, $VMCHAMP_VIRTIOFSD, $VMCHAMP_QEMU_DATA for developers, else
// the embedded bundle extracted to the cache. Never the host's own: vmchamp
// runs only the QEMU and virtiofsd it ships.
func VMTools() (qemu, virtiofsd, dataDir, source string, err error) {
	t := vmToolsNow()
	return t.qemu, t.virtiofsd, t.data, t.source, t.err
}

// vmToolsNow is VMTools with the bundle extracted, plus vsockd.
func vmToolsNow() vmTools {
	return vmToolsFrom(os.Getenv, embeddedTools)
}

// lookVMTools is VMTools without extracting anything, for status and ls.
func lookVMTools() vmTools {
	return vmToolsFrom(os.Getenv, embeddedLook)
}

type vmTools struct {
	qemu, virtiofsd, data, source string
	err                           error
	// vsockd (network closed): $VMCHAMP_VSOCKD, else the bundle's, never the
	// host's: upstream loses guest data, ours is patched
	// (tools/qemu-static/patches). Its absence is no err.
	vsockd string
	// From the bundle's VERSIONS; "" for a tool not from it.
	qemuVer, virtiofsdVer, vsockdVer string
	// bundled: data is the bundle's, checked against its SHA256SUMS.
	bundled bool
}

// vmToolsFrom applies env overrides on top of embedded, which is not called when env sets both binaries.
func vmToolsFrom(getenv func(string) string, embedded func() (vmTools, bool)) vmTools {
	t := vmToolsEnv(getenv, embedded)
	if p := getenv("VMCHAMP_VSOCKD"); p != "" {
		t.vsockd, t.vsockdVer = p, ""
	}
	return t
}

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

var embeddedTools = sync.OnceValues(func() (vmTools, bool) {
	if vmAssets == nil {
		return vmTools{}, false
	}
	base, err := vmAssetsBase()
	if err != nil {
		return vmTools{source: SourceEmbedded, err: err}, true
	}
	// The lock is held until exit, so no run removes this version under us.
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

// lookEmbedded is the bundle's tools as (to be) extracted to base; vsockd
// only if the extracted copy or the bundle's SHA256SUMS (its first file) has it.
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

// bundleTools is the bundle's tools in dir; qemu is unknownVersion without VERSIONS.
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

type bundleVersions struct{ qemu, virtiofsd, vsockd string }

func readVersions(path string, bundle []byte) bundleVersions {
	b, err := os.ReadFile(path)
	if err != nil {
		if b, err = bundleFile(bundle, "VERSIONS"); err != nil {
			return bundleVersions{}
		}
	}
	return parseVersions(string(b))
}

// parseVersions reads VERSIONS lines like "qemu 11.1.3 sha256:…" (tools/qemu-static).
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

// maxVersions bounds a file read from a bundle.
const maxVersions = 1 << 20

// bundleFile reads name from the tar.xz bundle, decompressing only up to it.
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

func bundleDir(base string, bundle []byte) string {
	sum := sha256.Sum256(bundle)
	return filepath.Join(base, hex.EncodeToString(sum[:])[:12])
}

// untarXZ extracts dirs and regular files of b into dir; only the known binaries get 0755.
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
			if b := filepath.Base(name); b == "virtiofsd" || b == vsockdName || b == viewerBin || b == krunBin || b == gpuViewBin || strings.HasPrefix(b, "qemu-system-") {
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

// checkSums checks every file in dir against dir/SHA256SUMS, which must list exactly them.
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
