package engine

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/ulikunitz/xz"
)

func TestVMToolsOrder(t *testing.T) {
	emb := vmTools{qemu: "/c/qemu", virtiofsd: "/c/virtiofsd", data: "/c/share", source: SourceEmbedded}
	for _, c := range []struct {
		name      string
		env       map[string]string
		embedded  bool
		want      vmTools
		embCalled bool
	}{
		{"embedded", nil, true, emb, true},
		{"no bundle", nil, false, vmTools{err: errNoBundle}, true},
		{"env both", map[string]string{"VMCHAMP_QEMU": "/e/q", "VMCHAMP_VIRTIOFSD": "/e/v"}, true,
			vmTools{qemu: "/e/q", virtiofsd: "/e/v", source: SourceEnv}, false},
		{"env all", map[string]string{"VMCHAMP_QEMU": "/e/q", "VMCHAMP_VIRTIOFSD": "/e/v", "VMCHAMP_QEMU_DATA": "/e/d"}, true,
			vmTools{qemu: "/e/q", virtiofsd: "/e/v", data: "/e/d", source: SourceEnv}, false},
		{"env virtiofsd", map[string]string{"VMCHAMP_VIRTIOFSD": "/e/v"}, true,
			vmTools{qemu: "/c/qemu", virtiofsd: "/e/v", data: "/c/share", source: SourceEnv}, true},
		{"env qemu, no bundle", map[string]string{"VMCHAMP_QEMU": "/e/q"}, false,
			vmTools{qemu: "/e/q", source: SourceEnv, err: errNoBundle}, true},
		{"env both, no bundle", map[string]string{"VMCHAMP_QEMU": "/e/q", "VMCHAMP_VIRTIOFSD": "/e/v"}, false,
			vmTools{qemu: "/e/q", virtiofsd: "/e/v", source: SourceEnv}, false},
		{"env data", map[string]string{"VMCHAMP_QEMU_DATA": "/e/d"}, true,
			vmTools{qemu: "/c/qemu", virtiofsd: "/c/virtiofsd", data: "/e/d", source: SourceEnv}, true},
	} {
		called := false
		got := vmToolsFrom(func(k string) string { return c.env[k] },
			func() (vmTools, bool) { called = true; return emb, c.embedded })
		if got != c.want || called != c.embCalled {
			t.Errorf("%s: %+v (embedded called %v), want %+v", c.name, got, called, c.want)
		}
	}

	boom := vmTools{source: SourceEmbedded, err: errors.New("boom")}
	got := vmToolsFrom(func(k string) string { return map[string]string{"VMCHAMP_VIRTIOFSD": "/e/v"}[k] },
		func() (vmTools, bool) { return boom, true })
	if got.err == nil || got.source != SourceEmbedded {
		t.Errorf("embedded error lost: %+v", got)
	}
	// Never the host's QEMU: without the bundle, none.
	none := vmToolsFrom(func(string) string { return "" }, func() (vmTools, bool) { return vmTools{}, false })
	if !errors.Is(none.err, errVMToolMissing) || none.qemu != "" || !strings.Contains(none.err.Error(), "build.sh") {
		t.Errorf("none: %+v", none)
	}
}

// fakeBundle is a tar.xz with files and a SHA256SUMS of sums (name to
// content; nil = the real sums of files).
func fakeBundle(t *testing.T, files, sums map[string]string) []byte {
	t.Helper()
	if sums == nil {
		sums = map[string]string{}
		for n, c := range files {
			h := sha256.Sum256([]byte(c))
			sums[n] = hex.EncodeToString(h[:])
		}
	}
	var s strings.Builder
	for n, h := range sums {
		fmt.Fprintf(&s, "%s  %s\n", h, n)
	}
	var b bytes.Buffer
	xw, err := xz.NewWriter(&b)
	if err != nil {
		t.Fatal(err)
	}
	tw := tar.NewWriter(xw)
	tw.WriteHeader(&tar.Header{Name: "share/", Typeflag: tar.TypeDir, Mode: 0o755})
	all := map[string]string{"SHA256SUMS": s.String()}
	for n, c := range files {
		all[n] = c
	}
	for n, c := range all {
		if err := tw.WriteHeader(&tar.Header{Name: n, Typeflag: tar.TypeReg, Mode: 0o600, Size: int64(len(c))}); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(c))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := xw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func goodFiles(v string) map[string]string {
	return map[string]string{
		"qemu-system-x86_64":      "#!/bin/sh\necho QEMU emulator version " + v + "\n",
		"virtiofsd":               "#!/bin/sh\n",
		"share/linuxboot_dma.bin": "rom",
		"VERSIONS":                "qemu " + v + "\n",
	}
}

// lookEmbedded writes nothing: the versions come from the bundle until it
// is extracted, then from the extracted copy.
func TestLookEmbedded(t *testing.T) {
	base := filepath.Join(t.TempDir(), "vmassets")
	files := goodFiles("1.0")
	files["VERSIONS"] = "qemu 1.0 sha256:x\nvirtiofsd v2.0 commit:y\nimage alpine\n"
	b := fakeBundle(t, files, nil)
	got := lookEmbedded(base, b)
	if got.qemuVer != "1.0" || got.virtiofsdVer != "2.0" || got.source != SourceEmbedded || !got.bundled || got.err != nil {
		t.Errorf("not extracted: %+v", got)
	}
	if _, err := os.Stat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lookEmbedded made %s: %v", base, err)
	}
	dir, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	if got.qemu != filepath.Join(dir, qemuBin) || got.data != filepath.Join(dir, "share") {
		t.Errorf("paths %+v, extracted to %s", got, dir)
	}
	os.Chmod(filepath.Join(dir, "VERSIONS"), 0o644)
	os.WriteFile(filepath.Join(dir, "VERSIONS"), []byte("qemu 1.1\n"), 0o644)
	if got := lookEmbedded(base, b); got.qemuVer != "1.1" || got.virtiofsdVer != "" {
		t.Errorf("extracted: %+v", got)
	}

	// An env override drops the bundle's version of what it replaces.
	env := vmToolsFrom(func(k string) string { return map[string]string{"VMCHAMP_QEMU": "/e/q"}[k] },
		func() (vmTools, bool) { return lookEmbedded(base, b), true })
	if env.qemuVer != "" || env.bundled || env.virtiofsdVer != "" {
		t.Errorf("env qemu: %+v", env)
	}
}

// A bundle without VERSIONS: qemu's version is unknown, and nothing is
// extracted to find out.
func TestLookEmbeddedNoVersions(t *testing.T) {
	base := filepath.Join(t.TempDir(), "vmassets")
	files := goodFiles("1.0")
	delete(files, "VERSIONS")
	got := lookEmbedded(base, fakeBundle(t, files, nil))
	if got.qemuVer != unknownVersion || got.virtiofsdVer != "" || got.err != nil {
		t.Errorf("no VERSIONS: %+v", got)
	}
	if _, err := os.Stat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lookEmbedded made %s: %v", base, err)
	}
}

func TestParseVersions(t *testing.T) {
	b, err := os.ReadFile("vmassets/vmassets-" + runtime.GOARCH + ".tar.xz")
	if err != nil {
		t.Skip("no bundle:", err)
	}
	v, err := bundleFile(b, "VERSIONS")
	if err != nil {
		t.Fatal(err)
	}
	if got := parseVersions(string(v)); got.qemu == "" || got.virtiofsd == "" || strings.HasPrefix(got.virtiofsd, "v") || got.vsockd == "" {
		t.Errorf("bundle's VERSIONS: %+v", got)
	}
	if !bundleLists(b, vsockdName) {
		t.Error("the bundle has no vhost-device-vsock")
	}
}

// vhost-device-vsock is the bundle's only if the bundle has it: before
// extraction by its SHA256SUMS, after by the file; VMCHAMP_VSOCKD
// overrides it; the host's never counts.
func TestVsockdTool(t *testing.T) {
	base := filepath.Join(t.TempDir(), "vmassets")
	files := goodFiles("1.0")
	files[vsockdName] = "#!/bin/sh\n"
	files["VERSIONS"] = "qemu 1.0\nvirtiofsd v1.15.0 commit:x\nvhost-device-vsock main@ff9c679 commit:ff9c67975d\n"
	b := fakeBundle(t, files, nil)
	got := lookEmbedded(base, b)
	if got.vsockd != filepath.Join(bundleDir(base, b), vsockdName) || got.vsockdVer != "main@ff9c679" {
		t.Errorf("not extracted: %+v", got)
	}
	if _, err := os.Stat(base); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("lookEmbedded made %s: %v", base, err)
	}
	dir, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, vsockdName)); err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("extracted vhost-device-vsock: %v %v", fi, err)
	}
	if got := lookEmbedded(base, b); got.vsockd != filepath.Join(dir, vsockdName) {
		t.Errorf("extracted: %+v", got)
	}
	os.Remove(filepath.Join(dir, vsockdName))
	if got := lookEmbedded(base, b); got.vsockd != "" || got.vsockdVer != "" {
		t.Errorf("extracted, file gone: %+v", got)
	}

	// A bundle without it: none, whatever VERSIONS says.
	delete(files, vsockdName)
	old := fakeBundle(t, files, nil)
	if got := lookEmbedded(filepath.Join(t.TempDir(), "vmassets"), old); got.vsockd != "" {
		t.Errorf("bundle without it: %+v", got)
	}

	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	if got := vmToolsFrom(env(nil), func() (vmTools, bool) { return vmTools{}, false }); got.vsockd != "" {
		t.Errorf("no bundle: %+v", got)
	}
	got = vmToolsFrom(env(map[string]string{"VMCHAMP_VSOCKD": "/e/vsockd"}), func() (vmTools, bool) { return lookEmbedded(base, b), true })
	if got.vsockd != "/e/vsockd" || got.vsockdVer != "" {
		t.Errorf("env: %+v", got)
	}
}

func TestExtractVMAssets(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("vm assets: the in-use scan reads /proc (vm backend, Linux only so far)")
	}
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // the lock's queue (LockFile)
	base := filepath.Join(t.TempDir(), "vmassets")
	b := fakeBundle(t, goodFiles("1.0"), nil)
	dir, err := extractVMAssets(base, b)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(b)
	if filepath.Base(dir) != hex.EncodeToString(sum[:])[:12] {
		t.Errorf("dir %s", dir)
	}
	for n, mode := range map[string]os.FileMode{"qemu-system-x86_64": 0o755, "virtiofsd": 0o755, "VERSIONS": 0o644, "share/linuxboot_dma.bin": 0o644, ".": 0o755} {
		fi, err := os.Stat(filepath.Join(dir, n))
		if err != nil || fi.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %v", n, fi.Mode(), err, mode)
		}
	}
	// Extracted is extracted: a changed file stays.
	os.WriteFile(filepath.Join(dir, "VERSIONS"), []byte("x"), 0o644)
	if d2, err := extractVMAssets(base, b); err != nil || d2 != dir {
		t.Fatal(d2, err)
	}
	if c, _ := os.ReadFile(filepath.Join(dir, "VERSIONS")); string(c) != "x" {
		t.Error("extracted again")
	}

	// A new version prunes the old one, unused, and leftover temp dirs.
	os.Mkdir(filepath.Join(base, ".tmp-123"), 0o700)
	b2 := fakeBundle(t, goodFiles("2.0"), nil)
	dir2, err := extractVMAssets(base, b2)
	if err != nil {
		t.Fatal(err)
	}
	ents, _ := os.ReadDir(base)
	var left []string
	for _, e := range ents {
		left = append(left, e.Name())
	}
	if want := []string{".lock", filepath.Base(dir2), filepath.Base(dir2) + ".lock"}; strings.Join(left, " ") != strings.Join(want, " ") {
		t.Errorf("left %v, want %v", left, want)
	}
}

func TestExtractVMAssetsRefused(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // the lock's queue (LockFile)
	bad := goodFiles("1.0")
	sums := map[string]string{}
	for n := range bad {
		sums[n] = strings.Repeat("0", 64)
	}
	unlisted := goodFiles("1.0")
	listed := map[string]string{}
	for n, c := range unlisted {
		if n != "virtiofsd" {
			h := sha256.Sum256([]byte(c))
			listed[n] = hex.EncodeToString(h[:])
		}
	}
	missing := goodFiles("1.0")
	missingSums := map[string]string{"gone": strings.Repeat("0", 64)}
	for n, c := range missing {
		h := sha256.Sum256([]byte(c))
		missingSums[n] = hex.EncodeToString(h[:])
	}
	for _, c := range []struct {
		name, want string
		b          []byte
	}{
		{"mismatch", "sha256", fakeBundle(t, bad, sums)},
		{"unlisted", "virtiofsd: not in SHA256SUMS", fakeBundle(t, unlisted, listed)},
		{"missing", "gone: missing", fakeBundle(t, missing, missingSums)},
		{"not xz", "", []byte("junk")},
	} {
		base := filepath.Join(t.TempDir(), "vmassets")
		_, err := extractVMAssets(base, c.b)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
		if ents, _ := os.ReadDir(base); len(ents) != 1 || ents[0].Name() != ".lock" {
			t.Errorf("%s: left %v", c.name, ents)
		}
	}
}

func TestExtractVMAssetsConcurrent(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir()) // the lock's queue (LockFile)
	base := filepath.Join(t.TempDir(), "vmassets")
	b := fakeBundle(t, goodFiles("1.0"), nil)
	var wg sync.WaitGroup
	dirs := make([]string, 8)
	errs := make([]error, 8)
	for i := range dirs {
		wg.Go(func() { dirs[i], errs[i] = extractVMAssets(base, b) })
	}
	wg.Wait()
	for i := range dirs {
		if errs[i] != nil || dirs[i] != dirs[0] {
			t.Errorf("%d: %s %v", i, dirs[i], errs[i])
		}
	}
	if err := checkSums(dirs[0]); err != nil {
		t.Error(err)
	}
	if ents, _ := os.ReadDir(base); len(ents) != 3 {
		t.Errorf("left %v", ents)
	}
}
