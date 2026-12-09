package tools

// Tests of tools/aur.sh: a temp repo with a throwaway minisign 2 release
// key, a fake release served from file:// and a fake makepkg (it sources
// the PKGBUILD with bash, as makepkg does). No network, no container.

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
	dir, repo, rel, key, pub string
	env                      []string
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

// newAurBox: a repo with tools/aur.sh, its templates, LICENSE,
// THIRD-PARTY.md and the throwaway key's public half as the release key,
// committed and tagged tag.
func newAurBox(t *testing.T, tag string) *aurBox {
	t.Helper()
	for _, n := range []string{"git", "curl", "minisign", "bash", "awk", "sha256sum"} {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("no %s here", n)
		}
	}
	if v, _ := exec.Command("minisign", "-v").Output(); !strings.HasPrefix(string(v), "minisign 2") {
		t.Skipf("minisign %s is not 2", v)
	}
	d := t.TempDir()
	b := &aurBox{dir: d, repo: filepath.Join(d, "repo"), rel: filepath.Join(d, "rel")}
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
		"AUR_RELEASES=file://" + b.rel, "AUR_RAW=https://raw.invalid",
	}
	kd := filepath.Join(d, "key")
	if err := os.MkdirAll(kd, 0o700); err != nil {
		t.Fatal(err)
	}
	b.key, b.pub = filepath.Join(kd, "k.key"), filepath.Join(kd, "k.pub")
	b.run(t, kd, nil, "minisign", "-G", "-W", "-p", b.pub, "-s", b.key)
	p, err := os.ReadFile(b.pub)
	if err != nil {
		t.Fatal(err)
	}
	pub := strings.Split(strings.TrimSpace(string(p)), "\n")[1]

	r := b.repo
	for _, f := range []string{"aur.sh", "aur/vmchamp-bin.PKGBUILD", "aur/vmchamp-git.PKGBUILD"} {
		c, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(r, "tools", f), string(c), 0o755)
	}
	write(t, filepath.Join(r, "internal/upgrade/release.go"), "package upgrade\n\nvar releaseKey = \""+pub+"\"\n", 0o644)
	write(t, filepath.Join(r, "LICENSE"), "GPL stub\n", 0o644)
	write(t, filepath.Join(r, "THIRD-PARTY.md"), "third party stub\n", 0o644)
	b.run(t, r, nil, "git", "init", "-q")
	b.run(t, r, nil, "git", "add", "-A")
	b.run(t, r, nil, "git", "commit", "-q", "-m", "init")
	b.run(t, r, nil, "git", "tag", "-a", tag, "-m", tag)
	return b
}

// release makes the release tag's SHA256SUMS (the files named: their
// content) and signs it with key for the trusted comment "vmchamp <comment>".
func (b *aurBox) release(t *testing.T, tag, key, comment string, files map[string]string) {
	t.Helper()
	dl := filepath.Join(b.rel, "download", tag)
	var sums strings.Builder
	for _, n := range []string{"vmchamp-linux-amd64", "vmassets-amd64.tar.xz", "THIRD-PARTY-GO.txt"} {
		if c, ok := files[n]; ok {
			sums.WriteString(sum([]byte(c)) + "  " + n + "\n")
		}
	}
	write(t, filepath.Join(dl, "SHA256SUMS"), sums.String(), 0o644)
	b.run(t, dl, nil, "minisign", "-S", "-s", key, "-m", "SHA256SUMS", "-t", "vmchamp "+comment)
}

func (b *aurBox) aur(t *testing.T, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(b.repo, "tools/aur.sh"), args...)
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
	b.release(t, "v0.2.0-beta.2", b.key, "0.2.0-beta.2", map[string]string{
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
	commit := strings.TrimSpace(b.run(t, b.repo, nil, "git", "rev-parse", "--short=7", "HEAD"))
	gp := readFile(t, filepath.Join(b.repo, "build/aur/vmchamp-git/PKGBUILD"))
	if !strings.Contains(gp, "\npkgver=0.2.0beta.2.r0.g"+commit+"\n") {
		t.Errorf("vmchamp-git/PKGBUILD has another pkgver:\n%s", gp)
	}
	if _, err := os.Stat(filepath.Join(b.repo, "build/aur/vmchamp-git/.SRCINFO")); err != nil {
		t.Error(err)
	}
	for _, w := range []string{
		"SHA256SUMS signed by the release key, for vmchamp 0.2.0-beta.2",
		"git clone ssh://aur@aur.archlinux.org/vmchamp-bin.git", "git clone ssh://aur@aur.archlinux.org/vmchamp-git.git",
		"git -C /tmp/aur-vmchamp-bin push", "nothing is pushed",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
}

// A release without THIRD-PARTY-GO.txt (0.1.0-beta.1) packages the
// licence files the tag has.
func TestAurNoGoLicences(t *testing.T) {
	b := newAurBox(t, "v1.0.0")
	b.release(t, "v1.0.0", b.key, "1.0.0", map[string]string{"vmchamp-linux-amd64": "binary"})
	out, err := b.aur(t, "1.0.0")
	if err != nil {
		t.Fatalf("aur.sh: %v\n%s", err, out)
	}
	pb := readFile(t, filepath.Join(b.repo, "build/aur/vmchamp-bin/PKGBUILD"))
	if !strings.Contains(pb, "\npkgver=1.0.0\n") || !strings.Contains(pb, "\n_licences=('LICENSE' 'THIRD-PARTY.md')\n") ||
		!strings.Contains(pb, `"THIRD-PARTY.md-${pkgver}::https://raw.invalid/${_tag}/THIRD-PARTY.md")`) {
		t.Errorf("PKGBUILD:\n%s", pb)
	}
	if !strings.Contains(out, "has no THIRD-PARTY-GO.txt") {
		t.Errorf("no note on THIRD-PARTY-GO.txt:\n%s", out)
	}
}

func TestAurRefuses(t *testing.T) {
	for _, c := range []struct {
		name, comment string
		otherKey      bool
		want          string
	}{
		{"another key", "0.2.0-rc.1", true, "does not verify with the release key"},
		{"another version's sums", "0.1.0", false, "is signed for another version"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newAurBox(t, "v0.2.0-rc.1")
			key := b.key
			if c.otherKey {
				kd := filepath.Join(b.dir, "other")
				_ = os.MkdirAll(kd, 0o700)
				key = filepath.Join(kd, "k.key")
				b.run(t, kd, nil, "minisign", "-G", "-W", "-p", filepath.Join(kd, "k.pub"), "-s", key)
			}
			b.release(t, "v0.2.0-rc.1", key, c.comment, map[string]string{"vmchamp-linux-amd64": "binary"})
			out, err := b.aur(t, "v0.2.0-rc.1")
			if err == nil || !strings.Contains(out, c.want) {
				t.Errorf("aur.sh: %v, want %q:\n%s", err, c.want, out)
			}
			if _, err := os.Stat(filepath.Join(b.repo, "build/aur/vmchamp-bin/PKGBUILD")); err == nil {
				t.Error("a PKGBUILD was written")
			}
		})
	}
	b := newAurBox(t, "v0.2.0")
	if out, err := b.aur(t, "v0.3.0"); err == nil || !strings.Contains(out, "no tag v0.3.0 here") {
		t.Errorf("no tag: %v\n%s", err, out)
	}
	if out, err := b.aur(t, "v0.3"); err == nil || !strings.Contains(out, "v0.3 is no version") {
		t.Errorf("no version: %v\n%s", err, out)
	}
}

// vmchamp-git's pkgver(): git describe without the "v", the pre-release
// written as vmchamp-bin writes it.
func TestAurGitPkgver(t *testing.T) {
	b := newAurBox(t, "v0.1.0-beta.2")
	gp, err := os.ReadFile("aur/vmchamp-git.PKGBUILD")
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(b.dir, "src")
	write(t, filepath.Join(src, "PKGBUILD"), string(gp), 0o644)
	if err := os.Rename(b.repo, filepath.Join(src, "vmchamp")); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(src, "vmchamp")
	pkgver := func() string {
		return strings.TrimSpace(b.run(t, src, nil, "bash", "-c", "set -e; . ./PKGBUILD; pkgver"))
	}
	hash := func() string { return strings.TrimSpace(b.run(t, repo, nil, "git", "rev-parse", "--short=7", "HEAD")) }
	if got, want := pkgver(), "0.1.0beta.2.r0.g"+hash(); got != want {
		t.Errorf("at the tag: %q, want %q", got, want)
	}
	for range 3 {
		b.run(t, repo, nil, "git", "commit", "-q", "--allow-empty", "-m", "x")
	}
	if got, want := pkgver(), "0.1.0beta.2.r3.g"+hash(); got != want {
		t.Errorf("3 after the tag: %q, want %q", got, want)
	}
	b.run(t, repo, nil, "git", "tag", "-a", "v0.1.0", "-m", "v0.1.0")
	b.run(t, repo, nil, "git", "commit", "-q", "--allow-empty", "-m", "x")
	got := pkgver()
	if want := "0.1.0.r1.g" + hash(); got != want {
		t.Errorf("after a release: %q, want %q", got, want)
	}
	if strings.HasPrefix(got, "v") || strings.ContainsAny(got, "-:/ ") {
		t.Errorf("pkgver %q: no v, -, :, / or space allowed", got)
	}
	// pacman's order where vercmp is at hand (Arch).
	if _, err := exec.LookPath("vercmp"); err == nil {
		for _, p := range [][2]string{
			{"0.1.0beta.2", "0.1.0beta.2.r3.gabc1234"}, {"0.1.0beta.2.r3.gabc1234", "0.1.0beta.10"},
			{"0.1.0beta.10", "0.1.0rc.1"}, {"0.1.0rc.1", "0.1.0"}, {"0.1.0", "0.1.0.r1.gabc1234"},
		} {
			if out := strings.TrimSpace(b.run(t, src, nil, "vercmp", p[0], p[1])); out != "-1" {
				t.Errorf("vercmp %s %s: %s, want -1", p[0], p[1], out)
			}
		}
	}
}

// vmchamp-bin's pkgver of each kind of version.
func TestAurPkgverOfVersion(t *testing.T) {
	for v, want := range map[string]string{"1.2.3": "1.2.3", "1.0.0-rc.1": "1.0.0rc.1", "1.0.0-rc-1": "1.0.0rc.1"} {
		b := newAurBox(t, "v"+v)
		b.release(t, "v"+v, b.key, v, map[string]string{"vmchamp-linux-amd64": "binary"})
		out, err := b.aur(t, "v"+v)
		if err != nil {
			t.Fatalf("%s: %v\n%s", v, err, out)
		}
		if pb := readFile(t, filepath.Join(b.repo, "build/aur/vmchamp-bin/PKGBUILD")); !strings.Contains(pb, "\npkgver="+want+"\n") {
			t.Errorf("%s: want pkgver %s:\n%s", v, want, pb)
		}
	}
}

// The PKGBUILDs' package(): the completions run /usr/bin/vmchamp, not the
// one in $pkgdir that prints them. vmchamp-git's vmchamp has --path;
// vmchamp-bin's may be a release without it (up to v0.1.0-beta.2), which
// names itself: sed rewrites that.
func TestAurPackageCompletions(t *testing.T) {
	// Each fake prints a line as the real scripts name the vmchamp they run.
	withPath := `#!/bin/sh
if [ "$1 $2" = "completion --path" ]; then echo "'$3' internal complete machines"; exit 0; fi
echo "'$0' internal complete machines"
`
	noPath := `#!/bin/sh
case "$*" in *--path*) echo 'error: unknown option --path' >&2; exit 2 ;; esac
echo "'$0' internal complete machines"
`
	for _, tc := range []struct{ pkg, fake string }{
		{"vmchamp-git", withPath}, {"vmchamp-bin", withPath}, {"vmchamp-bin", noPath},
	} {
		pb, err := os.ReadFile("aur/" + tc.pkg + ".PKGBUILD")
		if err != nil {
			t.Fatal(err)
		}
		d := t.TempDir()
		src, pkg := filepath.Join(d, "src"), filepath.Join(d, "pkg dir")
		write(t, filepath.Join(src, "PKGBUILD"), strings.NewReplacer("@PKGVER@", "1.0", "@LICENCES@", "LICENSE").Replace(string(pb)), 0o644)
		if tc.pkg == "vmchamp-git" {
			write(t, filepath.Join(src, "vmchamp/build/vmchamp"), tc.fake, 0o755)
			for _, f := range []string{"LICENSE", "THIRD-PARTY.md", "THIRD-PARTY-GO.txt"} {
				write(t, filepath.Join(src, "vmchamp", f), f, 0o644)
			}
		} else {
			write(t, filepath.Join(src, "vmchamp-1.0"), tc.fake, 0o755)
			write(t, filepath.Join(src, "LICENSE-1.0"), "LICENSE", 0o644)
		}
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
	}
}
