package tools

// The real install test of the AUR package vmchamp-bin (slow; Docker,
// pacman from the Arch Linux Archive):
//
//	VMCHAMP_AUR_INSTALL=1 DOCKER_HOST=unix:///var/run/docker.sock \
//	  go test -count=1 -v -run TestAurInstall ./tools/
//
// In the release Dockerfile's ARCH image (its digest), with base-devel,
// namcap and man-db from the archive of the image's day: tools/aur.sh
// writes the PKGBUILD of releases 1.0.0-beta.1 and 1.0.0 (a real static
// vmchamp of each, built as the release builds it but without the vm
// bundle; THIRD-PARTY-GO.txt; their SHA256SUMS) as an unprivileged user,
// as the stage aur does. A local HTTP server serves the release files
// and the tag's (AUR_RAW); a copy of the PKGBUILD has the GitHub release
// URL changed to it (only that). makepkg builds it, pacman -U installs
// it: the version, the files (binary, completions, licences, man pages:
// man -w finds them), provides and conflicts; namcap on the PKGBUILD and
// the package says nothing but what namcapAllowed lists. Then 1.0.0
// upgrades it. The image goes at the end if it was pulled here.

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// namcapAllowed: what namcap -m may say of vmchamp-bin. vmchamp is a
// static Go binary, not PIE (it is the vm initramfs's /init) and not
// stripped (options=('!strip')): no RELRO, no PIE, unstripped. The
// PKGBUILD itself: nothing.
var namcapAllowed = []string{
	"vmchamp-bin W: elffile-without-relro usr/bin/vmchamp",
	"vmchamp-bin W: elffile-nopie usr/bin/vmchamp",
	"vmchamp-bin W: elffile-unstripped usr/bin/vmchamp",
}

// archImage: the release Dockerfile's ARCH (tag and digest).
func archImage(t *testing.T) string {
	t.Helper()
	m := regexp.MustCompile(`(?m)^ARG ARCH=(\S+)$`).FindStringSubmatch(readFile(t, "release/Dockerfile"))
	if m == nil {
		t.Fatal("release/Dockerfile has no ARG ARCH=")
	}
	return m[1]
}

func TestAurInstall(t *testing.T) {
	if os.Getenv("VMCHAMP_AUR_INSTALL") == "" {
		t.Skip("VMCHAMP_AUR_INSTALL=1 runs it (Docker, pulls the Arch image and base-devel, a few minutes)")
	}
	if out, err := docker(t, "info", "--format", "{{.ServerVersion}}"); err != nil {
		t.Skipf("no docker: %v %s", err, out)
	}
	img := archImage(t)
	day := regexp.MustCompile(`:base-(\d{4})(\d{2})(\d{2})\.`).FindStringSubmatch(img)
	if day == nil {
		t.Fatalf("ARCH %s: no base-YYYYMMDD tag (the archive's day)", img)
	}
	archive := fmt.Sprintf("https://archive.archlinux.org/repos/%s/%s/%s/$repo/os/$arch", day[1], day[2], day[3])

	if _, err := docker(t, "image", "inspect", img); err != nil {
		if out, err := docker(t, "pull", "-q", img); err != nil {
			t.Fatalf("docker pull %s: %v\n%s", img, err, out)
		}
		t.Cleanup(func() {
			if out, err := docker(t, "rmi", img); err != nil {
				t.Logf("docker rmi %s: %v %s", img, err, out)
			}
		})
	}

	// ctx goes into the container: the tag's files aur.sh reads, each
	// release's SHA256SUMS. www is served: the release files and the
	// tag's (raw).
	d := t.TempDir()
	ctx, www := filepath.Join(d, "ctx"), filepath.Join(d, "www")
	for _, f := range []string{"tools/aur.sh", "tools/aur/vmchamp-bin.PKGBUILD", "LICENSE", "THIRD-PARTY.md"} {
		mode := os.FileMode(0o644)
		if strings.HasSuffix(f, ".sh") {
			mode = 0o755
		}
		write(t, filepath.Join(ctx, "src", f), readFile(t, filepath.Join("..", f)), mode)
	}
	versions := []string{"1.0.0-beta.1", "1.0.0"}
	for _, v := range versions {
		rel := filepath.Join(www, "releases/download/v"+v)
		bin := filepath.Join(rel, "vmchamp-linux-amd64")
		// As the stage build: CGO_ENABLED=0, -trimpath, the version by -ldflags.
		cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-X github.com/wubbl0rz/VmChamp/internal/version.release="+v, "-o", bin, "./cmd/vmchamp")
		cmd.Dir = ".."
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOOS=linux", "GOARCH=amd64")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build: %v\n%s", err, out)
		}
		write(t, filepath.Join(rel, "THIRD-PARTY-GO.txt"), readFile(t, "../THIRD-PARTY-GO.txt"), 0o644)
		sums := runIn(t, rel, nil, "sha256sum", "vmchamp-linux-amd64", "THIRD-PARTY-GO.txt")
		write(t, filepath.Join(ctx, "sums", "v"+v, "SHA256SUMS"), sums, 0o644)
		for _, f := range []string{"LICENSE", "THIRD-PARTY.md"} {
			write(t, filepath.Join(www, "raw", "v"+v, f), readFile(t, filepath.Join("..", f)), 0o644)
		}
	}

	ln, err := net.Listen("tcp", "0.0.0.0:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.FileServer(http.Dir(www))}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	url := fmt.Sprintf("http://host.docker.internal:%d", ln.Addr().(*net.TCPAddr).Port)

	name := fmt.Sprintf("vmchamp-aur-test-%d", os.Getpid())
	if out, err := docker(t, "run", "-d", "--rm", "--name", name, "--add-host", "host.docker.internal:host-gateway", img, "sleep", "1800"); err != nil {
		t.Fatalf("docker run: %v\n%s", err, out)
	}
	t.Cleanup(func() { _, _ = docker(t, "rm", "-f", name) })
	if out, err := docker(t, "cp", ctx, name+":/t"); err != nil {
		t.Fatalf("docker cp: %v\n%s", err, out)
	}
	sh := func(what, script string) string {
		t.Helper()
		out, err := docker(t, "exec", "-e", "LC_ALL=C", name, "bash", "-c", "set -euo pipefail\n"+script)
		if err != nil {
			t.Fatalf("%s: %v\n%s", what, err, tail(out, 40))
		}
		return out
	}

	// The archive of the image's day (-Syu: the image as it was, no
	// partial upgrade); the image's NoExtract of man pages goes (an Arch
	// system has them).
	out := sh("setup", `echo 'Server = `+archive+`' >/etc/pacman.d/mirrorlist
sed -i '\|^NoExtract *= *usr/share/man/|d' /etc/pacman.conf
pacman -Syu --needed --noconfirm base-devel namcap man-db >/tmp/pacman.log 2>&1 || { tail -30 /tmp/pacman.log; exit 1; }
useradd -m builder
chown -R builder: /t`)
	t.Logf("setup:\n%s", out)

	// build: aur.sh's PKGBUILD for v, the copy with the release URL
	// changed, makepkg; the package's path.
	build := func(v string) string {
		t.Helper()
		out := sh("aur.sh and makepkg "+v, `su builder -s /bin/bash -c 'set -e
cd /t/src && AUR_RAW=`+url+`/raw TMPDIR=/tmp tools/aur.sh --sums /t/sums/v`+v+`/SHA256SUMS --out /t/aur-`+v+` v`+v+`
cp -r /t/aur-`+v+`/vmchamp-bin /t/build-`+v+`
cd /t/build-`+v+`
sed -i "s|\${url}/releases/download/|`+url+`/releases/download/|" PKGBUILD
diff /t/aur-`+v+`/vmchamp-bin/PKGBUILD PKGBUILD | grep -c "^>" | grep -qx 2 || { echo "the copy differs in other than the two release URLs"; exit 1; }
makepkg --noconfirm >makepkg.log 2>&1 || { tail -30 makepkg.log; exit 1; }
ls "$PWD"/vmchamp-bin-*.pkg.tar.zst'`)
		lines := strings.Split(strings.TrimSpace(out), "\n")
		return lines[len(lines)-1]
	}
	namcap := func(path string) []string {
		t.Helper()
		var bad []string
		for _, l := range strings.Split(strings.TrimSpace(sh("namcap "+path, "namcap -m "+path)), "\n") {
			if l != "" && !slices.Contains(namcapAllowed, l) {
				bad = append(bad, l)
			}
		}
		return bad
	}

	a, b := versions[0], versions[1]
	pkgA := build(a)
	out = sh("pacman -U "+a, "pacman -U --noconfirm "+pkgA+` >/dev/null
vmchamp --version
man -w vmchamp vmchamp-start
echo files:
pacman -Qlq vmchamp-bin | grep -v '/$'
echo info:
pacman -Qi vmchamp-bin | grep -E '^(Name|Version|Provides|Conflicts With) '
pacman -T vmchamp
for f in /usr/share/bash-completion/completions/vmchamp /usr/share/zsh/site-functions/_vmchamp /usr/share/fish/vendor_completions.d/vmchamp.fish; do
	grep -qF /usr/bin/vmchamp "$f" || { echo "$f does not run /usr/bin/vmchamp"; exit 1; }
	! grep -qF /t/ "$f" || { echo "$f names the build path"; exit 1; }
done
bash -c '. /usr/share/bash-completion/completions/vmchamp && complete -p vmchamp'`)
	t.Logf("installed %s:\n%s", a, tail(out, 60))
	if !strings.HasPrefix(out, "vmchamp "+a+"\n") {
		t.Errorf("vmchamp --version: not %s", a)
	}
	for _, w := range []string{
		"\n/usr/share/man/man1/vmchamp.1.gz\n/usr/share/man/man1/vmchamp-start.1.gz\n",
		"\nName            : vmchamp-bin\n", "\nVersion         : 1.0.0beta.1-1\n",
		"\nProvides        : vmchamp=1.0.0beta.1\n", "\nConflicts With  : vmchamp\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("lacks %q", w)
		}
	}
	// The files: exactly the binary, the three completions, the three
	// licences and man pages (man1 and man7, gzipped by makepkg).
	files := strings.Split(strings.TrimSpace(strings.Split(strings.Split(out, "files:\n")[1], "info:\n")[0]), "\n")
	want := []string{
		"/usr/bin/vmchamp",
		"/usr/share/bash-completion/completions/vmchamp",
		"/usr/share/fish/vendor_completions.d/vmchamp.fish",
		"/usr/share/licenses/vmchamp/LICENSE",
		"/usr/share/licenses/vmchamp/THIRD-PARTY-GO.txt",
		"/usr/share/licenses/vmchamp/THIRD-PARTY.md",
		"/usr/share/zsh/site-functions/_vmchamp",
	}
	man := regexp.MustCompile(`^/usr/share/man/man([17])/[a-z0-9-]+\.([17])\.gz$`)
	var rest []string
	var pages int
	for _, f := range files {
		if m := man.FindStringSubmatch(f); m != nil && m[1] == m[2] {
			pages++
			continue
		}
		rest = append(rest, f)
	}
	if !slices.Equal(rest, want) || pages < 2 {
		t.Errorf("the package's files (besides %d man pages): %q, want %q", pages, rest, want)
	}

	for _, p := range []string{"/t/aur-" + a + "/vmchamp-bin/PKGBUILD", pkgA} {
		if bad := namcap(p); len(bad) > 0 {
			t.Errorf("namcap %s says what namcapAllowed lacks:\n%s", p, strings.Join(bad, "\n"))
		}
	}

	pkgB := build(b)
	out = sh("pacman -U "+b, "pacman -U --noconfirm "+pkgB+` >/dev/null
vmchamp --version
pacman -Q vmchamp-bin`)
	t.Logf("upgraded to %s:\n%s", b, out)
	if out != "vmchamp "+b+"\nvmchamp-bin 1.0.0-1\n" {
		t.Errorf("not upgraded to %s", b)
	}
}
