package engine

import (
	"bytes"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"github.com/ulikunitz/xz"
)

// Machines run vmchamp too (container boot, the guest tools, the builder's
// /init): a static linux build of the machine's arch. On a Linux host of
// that arch it is this very binary; elsewhere (a Mac) a linux build made
// from the same source with it and embedded (build tag guestbin, see
// build.sh), unpacked into the cache once.

// guestBinaries are the embedded xz-compressed linux builds by GOARCH; a var for tests.
var guestBinaries = map[string][]byte{}

// guestBinOS is the OS whose own binary can be a guest; a var for tests.
var guestBinOS = runtime.GOOS

// elfMachine is the ELF machine of a linux build per GOARCH.
var elfMachine = map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}

// GuestBinary is the path of a static linux/arch build of this vmchamp.
func GuestBinary(arch string) (string, error) {
	if guestBinOS == "linux" && arch == runtime.GOARCH {
		p, err := helperExe()
		if err != nil {
			return "", err
		}
		return p, staticELF(p)
	}
	if p := emulatedGuestBin(arch); p != "" && Emulated(arch) {
		return p, checkGuestELF(p, arch)
	}
	xzb := guestBinaries[arch]
	if xzb == nil {
		return "", errNoGuestBinary(arch)
	}
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return unpackGuestBinary(filepath.Join(cache, "guest"), arch, xzb)
}

// errNoGuestBinary: this vmchamp has no linux/arch build inside.
func errNoGuestBinary(arch string) error {
	return fmt.Errorf("this vmchamp (%s/%s) has no linux/%s build inside for machines (build.sh embeds one)", runtime.GOOS, runtime.GOARCH, arch)
}

// unpackGuestBinary unpacks xzb into root/<sha256[:16] of xzb>/vmchamp
// unless there, checked as a static linux/arch ELF binary.
func unpackGuestBinary(root, arch string, xzb []byte) (string, error) {
	dir := filepath.Join(root, guestDirName(xzb))
	bin := filepath.Join(dir, "vmchamp")
	if checkGuestELF(bin, arch) == nil {
		return bin, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	r, err := xz.NewReader(bytes.NewReader(xzb))
	if err != nil {
		return "", fmt.Errorf("the linux/%s build inside: %w", arch, err)
	}
	tmp, err := os.MkdirTemp(root, "new-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	f, err := os.OpenFile(filepath.Join(tmp, "vmchamp"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("the linux/%s build inside: %w", arch, err)
	}
	if err := checkGuestELF(filepath.Join(tmp, "vmchamp"), arch); err != nil {
		return "", err
	}
	os.RemoveAll(dir) // incomplete or wrong: not checked above
	if err := os.Rename(tmp, dir); err != nil {
		return "", err
	}
	return bin, nil
}

// guestDirName names the dir an embedded build xzb is unpacked into.
func guestDirName(xzb []byte) string {
	sum := sha256.Sum256(xzb)
	return hex.EncodeToString(sum[:])[:16]
}

// OldGuestBinaries are the unpacked linux builds of other vmchamp builds
// (each upgrade on a Mac leaves the one before): the dirs in the cache's
// guest folder that none of this vmchamp's own builds names, and what
// they take. Nothing runs from them (the guest gets a copy), and a
// vmchamp whose dir is gone unpacks it again.
func OldGuestBinaries() (dirs []string, size int64, err error) {
	cache, err := CacheRoot()
	if err != nil {
		return nil, 0, err
	}
	root := filepath.Join(cache, "guest")
	own := map[string]bool{}
	for _, b := range guestBinaries {
		own[guestDirName(b)] = true
	}
	entries, err := os.ReadDir(root)
	if os.IsNotExist(err) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	for _, e := range entries {
		if !e.IsDir() || own[e.Name()] {
			continue
		}
		d := filepath.Join(root, e.Name())
		dirs = append(dirs, d)
		size += treeUsage(d)
	}
	return dirs, size, nil
}

// RemoveGuestBinaries removes dirs of OldGuestBinaries.
func RemoveGuestBinaries(dirs []string) error {
	for _, d := range dirs {
		if err := os.RemoveAll(d); err != nil {
			return err
		}
	}
	return nil
}

// checkGuestELF checks p is a static linux ELF binary for arch.
func checkGuestELF(p, arch string) error {
	f, err := elf.Open(p)
	if err != nil {
		return err
	}
	m := f.Machine
	f.Close()
	if want, ok := elfMachine[arch]; !ok || m != want {
		return fmt.Errorf("%s: a %s binary, not %s", p, m, arch)
	}
	return staticELF(p)
}

// HasGuestBinary tells whether this vmchamp has a guest binary of its own
// arch, which vm machines and the builder run: without one none starts.
func HasGuestBinary() bool {
	return guestBinOS == "linux" || guestBinaries[runtime.GOARCH] != nil
}

// goArch maps the engine Info's architecture name back to GOARCH ("" if unknown).
func goArch(engine string) string {
	for g, e := range engineArch {
		if engine == e || engine == g {
			return g
		}
	}
	return ""
}
