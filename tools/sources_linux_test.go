package tools

// tools/sources.sh's checks before it downloads anything: the bundle it
// reads VERSIONS from must be the recorded one, and with
// VMASSETS_ENGINE=none (the release Dockerfile's stage sources) cargo
// must be the bundle's Rust. Run against this repo's own files, with a
// fake cargo and rustc; it stops before any network step.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func sourcesRun(t *testing.T, rustc string, args ...string) (string, error) {
	t.Helper()
	for _, n := range []string{"bash", "curl", "git", "tar", "xz", "sha256sum", "sha512sum", "timeout"} {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("no %s here", n)
		}
	}
	d := t.TempDir()
	bin := filepath.Join(d, "bin")
	write(t, filepath.Join(bin, "cargo"), "#!/bin/sh\necho 'fake cargo: not to be run' >&2\nexit 1\n", 0o755)
	write(t, filepath.Join(bin, "rustc"), "#!/bin/sh\necho '"+rustc+"'\n", 0o755)
	cmd := exec.Command("./sources.sh", args...)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "VMASSETS_ENGINE=none",
		"VMCHAMP_SOURCES_WORK="+filepath.Join(d, "work"))
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestSourcesBundleNotRecorded(t *testing.T) {
	junk := filepath.Join(t.TempDir(), "vmassets-amd64.tar.xz")
	write(t, junk, "not the bundle", 0o644)
	out, err := sourcesRun(t, "rustc 1.0.0", "--bundle", junk, "--no-licence-check", "9.9.9", t.TempDir())
	mustFail(t, out, err, "is not the bundle tools/qemu-static/vmassets-amd64.sha256 records")
}

// The recorded bundle (from vmassets' cache or the placed copy; skipped
// without one) with another rustc here.
func TestSourcesRustcNotTheBundles(t *testing.T) {
	rec, err := os.ReadFile("qemu-static/vmassets-amd64.sha256")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Fields(string(rec))[0]
	bundle := ""
	home, _ := os.UserHomeDir()
	for _, c := range []string{"../internal/engine/vmassets/vmassets-amd64.tar.xz", filepath.Join(home, ".cache/vmchamp-build/vmassets", want+".tar.xz")} {
		if b, err := os.ReadFile(c); err == nil {
			s := sha256.Sum256(b)
			if hex.EncodeToString(s[:]) == want {
				// sources.sh runs elsewhere: the placed copy's path is
				// relative to here.
				bundle, _ = filepath.Abs(c)
				break
			}
		}
	}
	if bundle == "" {
		t.Skip("no recorded bundle here (tools/vmassets.sh get)")
	}
	out, err := sourcesRun(t, "rustc 1.0.0 (0000000 2020-01-01)", "--bundle", bundle, "--no-licence-check", "9.9.9", t.TempDir())
	mustFail(t, out, err, "VMASSETS_ENGINE=none: rustc 1.0.0 (0000000 2020-01-01) here, the bundle was built with rustc ")
}
