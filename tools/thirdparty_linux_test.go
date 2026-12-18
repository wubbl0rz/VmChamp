package tools

// tools/release/third-party.sh check-bundle: a bundle without
// THIRD-PARTY.txt, or without the text of one of its parts, fails the
// release's build stages.

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func thirdPartyBundle(t *testing.T, versions, text string) string {
	t.Helper()
	d := t.TempDir()
	src := filepath.Join(d, "src")
	write(t, filepath.Join(src, "VERSIONS"), versions, 0o644)
	files := []string{"VERSIONS"}
	if text != "" {
		write(t, filepath.Join(src, "THIRD-PARTY.txt"), text, 0o644)
		files = append(files, "THIRD-PARTY.txt")
	}
	b := filepath.Join(d, "bundle.tar.xz")
	if out, err := exec.Command("tar", append([]string{"-C", src, "-cJf", b}, files...)...).CombinedOutput(); err != nil {
		t.Skipf("tar -J: %v: %s", err, out)
	}
	return b
}

func viewerText(skip string) string {
	var b strings.Builder
	b.WriteString("Licences of what vmchamp-gpuview links in.\n")
	for _, n := range []string{"SDL3 3.4.22", "GLib 2.90.2", "LibVNCServer 0.9.15 (libvncclient)", "keycodemapdb (key table)",
		"libffi (Ubuntu's)", "PCRE2 (Ubuntu's)", "zlib (Ubuntu's)", "libwayland (Ubuntu's)"} {
		if strings.HasPrefix(n, skip+" ") {
			b.WriteString("\n==== " + n + ": COPYING, X\n\n\n")
			continue
		}
		b.WriteString("\n==== " + n + ": COPYING, X\n\nthe text\n")
	}
	return b.String()
}

func TestThirdPartyCheckBundle(t *testing.T) {
	const versions = "sdl3 3.4.22 sha256:00\nglib 2.90.2 sha256:00\n"
	run := func(b string) (string, error) {
		out, err := exec.Command("./release/third-party.sh", "check-bundle", b).CombinedOutput()
		return string(out), err
	}
	if out, err := run(thirdPartyBundle(t, versions, viewerText(""))); err != nil {
		t.Fatalf("a complete viewer bundle: %v: %s", err, out)
	}
	out, err := run(thirdPartyBundle(t, versions, ""))
	mustFail(t, out, err, "no THIRD-PARTY.txt (rebuild the bundle)")
	out, err = run(thirdPartyBundle(t, versions, viewerText("PCRE2")))
	mustFail(t, out, err, "no licence text of PCRE2")
	out, err = run(thirdPartyBundle(t, "qemu 11.1.4 sha256:00\nvirglrenderer 1.3.0 commit:00\n", viewerText("")))
	mustFail(t, out, err, "no licence text of QEMU")
}
