package tools

// Tests of tools/aur.sh: a temp repo (the tag's tree, as the release
// Dockerfile's aur stage has it), a SHA256SUMS of fake release files
// and a fake makepkg (it sources the PKGBUILD with bash, as makepkg
// does). No network, no container.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type aurBox struct {
	dir, repo, sums string
	env             []string
}

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func (b *aurBox) run(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(append([]string{}, b.env...), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

// newAurBox: a repo with tools/aur.sh, its templates, LICENSE and
// THIRD-PARTY.md, committed and tagged tag.
func newAurBox(t *testing.T, tag string) *aurBox {
	t.Helper()
	for _, n := range []string{"git", "bash", "awk", "sha256sum"} {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("no %s here", n)
		}
	}
	if os.Getuid() == 0 {
		t.Skip("aur.sh refuses root, as makepkg does")
	}
	d := t.TempDir()
	b := &aurBox{dir: d, repo: filepath.Join(d, "repo"), sums: filepath.Join(d, "SHA256SUMS")}
	bin := filepath.Join(d, "bin")
	// makepkg --printsrcinfo, faked: bash sources the PKGBUILD.
	write(t, filepath.Join(bin, "makepkg"), `#!/bin/bash
set -e
[ "$1" = --printsrcinfo ] || exit 1
. ./PKGBUILD
echo "pkgbase = $pkgname"
echo "	pkgver = $pkgver"
for s in "${source[@]}"; do echo "	source = $s"; done
for s in "${sha256sums[@]}"; do echo "	sha256sums = $s"; done
`, 0o755)
	b.env = []string{
		"PATH=" + bin + ":" + os.Getenv("PATH"), "HOME=" + filepath.Join(d, "home"), "LC_ALL=C",
		"TMPDIR=" + d, "XDG_CACHE_HOME=" + filepath.Join(d, "cache"),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"AUR_RAW=https://raw.invalid",
	}
	r := b.repo
	for _, f := range []string{"aur.sh", "aur/vmchamp-bin.PKGBUILD"} {
		c, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(r, "tools", f), string(c), 0o755)
	}
	write(t, filepath.Join(r, "LICENSE"), "GPL stub\n", 0o644)
	write(t, filepath.Join(r, "THIRD-PARTY.md"), "third party stub\n", 0o644)
	b.run(t, r, nil, "git", "init", "-q")
	b.run(t, r, nil, "git", "add", "-A")
	b.run(t, r, nil, "git", "commit", "-q", "-m", "init")
	b.run(t, r, nil, "git", "tag", "-a", tag, "-m", tag)
	return b
}

// release writes the SHA256SUMS of the files named (their content), as
// the stage sums does.
func (b *aurBox) release(t *testing.T, files map[string]string) {
	t.Helper()
	var sums strings.Builder
	for _, n := range []string{"vmchamp-linux-amd64", "vmassets-amd64.tar.xz", "THIRD-PARTY-GO.txt"} {
		if c, ok := files[n]; ok {
			sums.WriteString(sum([]byte(c)) + "  " + n + "\n")
		}
	}
	write(t, b.sums, sums.String(), 0o644)
}

// aur runs aur.sh with --sums, then args.
func (b *aurBox) aur(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(b.repo, "tools/aur.sh"), append([]string{"--sums", b.sums}, args...)...)
	cmd.Dir = b.repo
	cmd.Env = b.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func readFile(t *testing.T, p string) string {
	t.Helper()
	c, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(c)
}

func TestAurWritesPackages(t *testing.T) {
	b := newAurBox(t, "v0.2.0-beta.2")
	b.release(t, map[string]string{
		"vmchamp-linux-amd64": "binary", "vmassets-amd64.tar.xz": "bundle", "THIRD-PARTY-GO.txt": "go licences",
	})
	out, err := b.aur(t, "v0.2.0-beta.2")
	if err != nil {
		t.Fatalf("aur.sh: %v\n%s", err, out)
	}
	pb := readFile(t, filepath.Join(b.repo, "build/aur/vmchamp-bin/PKGBUILD"))
	for _, w := range []string{
		"\n_tag=v0.2.0-beta.2\n", "\npkgver=0.2.0beta.2\n",
		"\n_licences=('LICENSE' 'THIRD-PARTY.md' 'THIRD-PARTY-GO.txt')\n",
		`"LICENSE-${pkgver}::https://raw.invalid/${_tag}/LICENSE"`,
		`"THIRD-PARTY-GO.txt-${pkgver}::${url}/releases/download/${_tag}/THIRD-PARTY-GO.txt")`,
		"sha256sums=('" + sum([]byte("binary")) + "'\n            '" + sum([]byte("GPL stub\n")) + "'\n            '" +
			sum([]byte("third party stub\n")) + "'\n            '" + sum([]byte("go licences")) + "')\n",
		`provides=("vmchamp=${pkgver}")`, "conflicts=('vmchamp')",
	} {
		if !strings.Contains(pb, w) {
			t.Errorf("vmchamp-bin/PKGBUILD lacks %q:\n%s", w, pb)
		}
	}
	if strings.Contains(pb, "@") && regexp.MustCompile(`@[A-Z]+@`).MatchString(pb) {
		t.Errorf("a placeholder is left:\n%s", pb)
	}
	si := readFile(t, filepath.Join(b.repo, "build/aur/vmchamp-bin/.SRCINFO"))
	if !strings.Contains(si, "pkgbase = vmchamp-bin\n\tpkgver = 0.2.0beta.2\n") ||
		!strings.Contains(si, "source = vmchamp-0.2.0beta.2::https://github.com/wubbl0rz/VmChamp/releases/download/v0.2.0-beta.2/vmchamp-linux-amd64") {
		t.Errorf(".SRCINFO:\n%s", si)
	}
	if w := "wrote build/aur/vmchamp-bin (pkgver 0.2.0beta.2)\n"; !strings.HasSuffix(out, w) {
		t.Errorf("output lacks %q:\n%s", w, out)
	}
}

// What it refuses: sums without the binary or THIRD-PARTY-GO.txt, no
// --sums, no version; nothing is written then.
func TestAurRefuses(t *testing.T) {
	b := newAurBox(t, "v1.0.0")
	run := func(name, want string, args ...string) {
		t.Helper()
		cmd := exec.Command(filepath.Join(b.repo, "tools/aur.sh"), args...)
		cmd.Dir = b.repo
		cmd.Env = b.env
		out, err := cmd.CombinedOutput()
		if err == nil || !strings.Contains(string(out), want) {
			t.Errorf("%s: %v, want %q:\n%s", name, err, want, out)
		}
		if _, err := os.Stat(filepath.Join(b.repo, "build/aur/vmchamp-bin/PKGBUILD")); err == nil {
			t.Errorf("%s: a PKGBUILD was written", name)
		}
	}
	b.release(t, map[string]string{"THIRD-PARTY-GO.txt": "go licences"})
	run("no binary", "lists no vmchamp-linux-amd64", "--sums", b.sums, "v1.0.0")
	b.release(t, map[string]string{"vmchamp-linux-amd64": "binary"})
	run("no go licences", "no THIRD-PARTY-GO.txt", "--sums", b.sums, "v1.0.0")
	b.release(t, map[string]string{"vmchamp-linux-amd64": "binary", "THIRD-PARTY-GO.txt": "go licences"})
	run("no sums", "no --sums", "v1.0.0")
	run("no version", "v0.3 is no version", "--sums", b.sums, "v0.3")
	_ = os.Remove(filepath.Join(b.repo, "LICENSE"))
	run("no licence", "no LICENSE", "--sums", b.sums, "v1.0.0")
}

// vmchamp-bin's pkgver of each kind of version.
func TestAurPkgverOfVersion(t *testing.T) {
	for v, want := range map[string]string{"1.2.3": "1.2.3", "1.0.0-rc.1": "1.0.0rc.1", "1.0.0-rc-1": "1.0.0rc.1"} {
		b := newAurBox(t, "v"+v)
		b.release(t, map[string]string{"vmchamp-linux-amd64": "binary", "THIRD-PARTY-GO.txt": "go licences"})
		out, err := b.aur(t, "v"+v)
		if err != nil {
			t.Fatalf("%s: %v\n%s", v, err, out)
		}
		if pb := readFile(t, filepath.Join(b.repo, "build/aur/vmchamp-bin/PKGBUILD")); !strings.Contains(pb, "\npkgver="+want+"\n") {
			t.Errorf("%s: want pkgver %s:\n%s", v, want, pb)
		}
	}
}

// vmchamp-bin's package(): the completions run /usr/bin/vmchamp, not the
// one in $pkgdir that prints them. Its vmchamp has --path, or is a release
// without it (up to v0.1.0-beta.2), which names itself: sed rewrites that.
// The man pages are what the binary writes.
func TestAurPackageCompletions(t *testing.T) {
	// Each fake prints a line as the real scripts name the vmchamp they run,
	// and writes a man page as vmchamp internal manpages does.
	manpages := `if [ "$1 $2" = "internal manpages" ]; then mkdir -p "$3/man1" && echo '.TH VMCHAMP 1' > "$3/man1/vmchamp.1"; exit 0; fi
`
	withPath := `#!/bin/sh
` + manpages + `if [ "$1 $2" = "completion --path" ]; then echo "'$3' internal complete machines"; exit 0; fi
echo "'$0' internal complete machines"
`
	noPath := `#!/bin/sh
` + manpages + `case "$*" in *--path*) echo 'error: unknown option --path' >&2; exit 2 ;; esac
echo "'$0' internal complete machines"
`
	for _, tc := range []struct{ pkg, fake string }{
		{"vmchamp-bin", withPath}, {"vmchamp-bin", noPath},
	} {
		pb, err := os.ReadFile("aur/" + tc.pkg + ".PKGBUILD")
		if err != nil {
			t.Fatal(err)
		}
		d := t.TempDir()
		src, pkg := filepath.Join(d, "src"), filepath.Join(d, "pkg dir")
		write(t, filepath.Join(src, "PKGBUILD"), strings.NewReplacer("@PKGVER@", "1.0", "@LICENCES@", "LICENSE").Replace(string(pb)), 0o644)
		write(t, filepath.Join(src, "vmchamp-1.0"), tc.fake, 0o755)
		write(t, filepath.Join(src, "LICENSE-1.0"), "LICENSE", 0o644)
		cmd := exec.Command("bash", "-c", `set -e; . ./PKGBUILD; srcdir=$PWD; package`)
		cmd.Dir = src
		cmd.Env = append(os.Environ(), "pkgdir="+pkg)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s package(): %v\n%s", tc.pkg, err, out)
		}
		for _, f := range []string{"bash-completion/completions/vmchamp", "zsh/site-functions/_vmchamp", "fish/vendor_completions.d/vmchamp.fish"} {
			got := readFile(t, filepath.Join(pkg, "usr/share", f))
			if got != "'/usr/bin/vmchamp' internal complete machines\n" {
				t.Errorf("%s %s:\n%s", tc.pkg, f, got)
			}
		}
		if got := readFile(t, filepath.Join(pkg, "usr/share/man/man1/vmchamp.1")); got != ".TH VMCHAMP 1\n" {
			t.Errorf("%s man page vmchamp.1:\n%s", tc.pkg, got)
		}
	}
}
