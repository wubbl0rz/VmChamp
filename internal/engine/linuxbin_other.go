//go:build !linux

package engine

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// A machine runs vmchamp itself (its boot step, tap client, guest tools), and
// so does the builder, as init. Here this binary is no Linux one: build.sh
// embeds a static Linux vmchamp of the same source and architecture (build
// tag linuxbin), gzipped; linuxExe unpacks it into the cache once.

// linuxBin is the gzipped Linux vmchamp, nil without the build tag.
var linuxBin []byte

var errNoLinuxBin = errors.New("this build has no Linux vmchamp in it, which machines run: build vmchamp with ./build.sh")

// HasLinuxBin tells whether this build can make machines: linuxExe has one.
func HasLinuxBin() bool { return linuxBin != nil }

// linuxBinKeep is how long another build's unpacked binary stays after its
// last use: two builds may start machines at once.
const linuxBinKeep = time.Hour

// linuxExe is the Linux vmchamp that runs in a machine and as the builder's
// init, unpacked at CacheRoot()/linuxbin/<sha256[:16] of linuxBin>.
func linuxExe() (string, error) {
	if linuxBin == nil {
		return "", errNoLinuxBin
	}
	cache, err := CacheRoot()
	if err != nil {
		return "", err
	}
	return unpackLinuxBin(filepath.Join(cache, "linuxbin"), linuxBin)
}

func unpackLinuxBin(root string, gz []byte) (string, error) {
	sum := sha256.Sum256(gz)
	p := filepath.Join(root, hex.EncodeToString(sum[:])[:16])
	now := time.Now()
	if fi, err := os.Lstat(p); err == nil && fi.Mode().IsRegular() {
		os.Chtimes(p, now, now) // in use (linuxBinKeep)
		return p, nil
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	// Renamed once whole, so a file named p always is.
	tmp, err := os.CreateTemp(root, "new-")
	if err != nil {
		return "", err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	r, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return "", fmt.Errorf("the Linux vmchamp in this build: %w", err)
	}
	if _, err := io.Copy(tmp, r); err != nil { // checks gzip's CRC too
		return "", fmt.Errorf("unpacking the Linux vmchamp: %w", err)
	}
	if err := linuxArch(tmp); err != nil {
		return "", err
	}
	if err := tmp.Chmod(0o500); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Rename(tmp.Name(), p); err != nil {
		return "", err
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if fi, err := e.Info(); err == nil && now.Sub(fi.ModTime()) > linuxBinKeep {
			os.Remove(filepath.Join(root, e.Name()))
		}
	}
	return p, nil
}

// linuxArch checks that f is an ELF binary of this host's architecture.
func linuxArch(f io.ReaderAt) error {
	e, err := elf.NewFile(f)
	if err != nil {
		return fmt.Errorf("the Linux vmchamp in this build: %w", err)
	}
	want := map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64}[runtime.GOARCH]
	if e.Machine != want {
		return fmt.Errorf("the Linux vmchamp in this build is for %s, not %s", e.Machine, want)
	}
	return nil
}
