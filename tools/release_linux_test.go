package tools

// Tests of tools/release.sh. Each run is in its own temp git repo with
// stubs and a PATH of real tools plus fakes: docker is a fake that logs
// its calls, writes fake release files for the stage out and runs the
// real minisig (built for a throwaway release key) for the signature
// check, as the repotools image does; curl fails (no GitHub). Nothing
// can be built, pushed or tagged outside the temp repo.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// The real programs release.sh and its stubs use.
var realTools = []string{
	"sh", "git", "tar", "gzip", "sha256sum", "sed", "awk", "grep", "cut", "od",
	"base64", "tr", "wc", "df", "mkdir", "rm", "mv", "chmod", "cat", "dirname",
	"head", "tail", "uname", "du", "env", "date", "ls", "sort", "mktemp",
	"id", "stat", "sleep", "rmdir", "cp", "touch",
}

// fakeDocker: version, buildx version and build (the stage out writes
// the release files, the stage check fails with FAKE_CHECK=fail), run
// (-d: the signing container; else minisig verify, run for real with
// the mount's folder for /r), exec (FAKE_EXEC: its exit code), rm.
// Every call goes to $FAKE_DOCKER_LOG, one line each.
const fakeDocker = `#!/bin/sh
echo "$*" >>"$FAKE_DOCKER_LOG"
case $1 in
version) [ -z "${FAKE_DOCKER_DOWN:-}" ] || exit 1; echo 29.10.1; exit 0 ;;
buildx) ;;
run)
	shift
	case " $* " in *" -d "*) exit 0 ;; *tools/pages-check.sh*) echo "pages-check.sh ran"; exit "${FAKE_PAGES:-0}" ;; esac
	src=
	while [ $# -gt 0 ]; do
		case $1 in -v) src=${2%:/r:ro}; shift ;; minisig) shift; break ;; esac
		shift
	done
	n=$#
	while [ $n -gt 0 ]; do
		a=$1
		shift
		set -- "$@" "$(echo "$a" | sed "s|^/r/|$src/|")"
		n=$((n - 1))
	done
	exec "$FAKE_MINISIG" "$@"
	;;
exec) echo "repo.sh --sign ran"; exit "${FAKE_EXEC:-0}" ;;
*) exit 0 ;;
esac
[ "$2" != version ] || { echo "github.com/docker/buildx v0.39.1 0123456"; exit 0; }
shift 2
target= dest= ver= ctx= from= vfrom=
while [ $# -gt 0 ]; do
	case $1 in
	--target) target=$2; shift ;;
	--output) case $2 in type=local,dest=*) dest=${2#type=local,dest=} ;; esac; shift ;;
	--build-arg) case $2 in VERSION=*) ver=${2#VERSION=} ;; BUNDLE_FROM=*) from=${2#BUNDLE_FROM=} ;; VIEWER_FROM=*) vfrom=${2#VIEWER_FROM=} ;; esac; shift ;;
	--build-context) ctx=${2#bundlectx=}; shift ;;
	-f | -t | --label | --no-cache-filter) shift ;;
	esac
	shift
done
# The context: a tar of the tag (git archive).
tar -tf - >"$FAKE_DOCKER_LOG.context.$target"
case $target in
check)
	[ "${FAKE_CHECK:-}" != fail ] || { echo "licences: THIRD-PARTY-GO.txt is stale" >&2; exit 1; }
	;;
out)
	[ "${FAKE_BUILD:-}" != fail ] || { echo "fake build: failed" >&2; exit 1; }
	[ "$from" != recorded ] || [ -s "$ctx/vmassets-amd64.tar.xz" ] || { echo "fake build: no bundle in $ctx" >&2; exit 1; }
	[ "$vfrom" != recorded ] || [ -s "$ctx/viewer-amd64.tar.xz" ] || { echo "fake build: no viewer bundle in $ctx" >&2; exit 1; }
	[ -s "$ctx/vmassets-darwin-arm64.tar.xz" ] || { echo "fake build: no macOS bundle in $ctx" >&2; exit 1; }
	[ -s "$ctx/vmassets-tcg-arm64.tar.xz" ] || { echo "fake build: no emulator bundle in $ctx" >&2; exit 1; }
	cd "$dest"
	for f in vmchamp-linux-amd64 vmassets-amd64.tar.xz viewer-amd64.tar.xz vmchamp-darwin-arm64 vmassets-darwin-arm64.tar.xz vmassets-tcg-arm64.tar.xz vmchamp-$ver-sources.tar.xz THIRD-PARTY-GO.txt vmchamp_${ver}_amd64.deb vmchamp-$ver-1.x86_64.rpm; do
		echo "$f" >"$f"
	done
	sha256sum vmchamp-linux-amd64 vmassets-amd64.tar.xz viewer-amd64.tar.xz vmchamp-$ver-sources.tar.xz THIRD-PARTY-GO.txt vmchamp_${ver}_amd64.deb vmchamp-$ver-1.x86_64.rpm >SHA256SUMS
	mkdir -p aur/vmchamp-bin
	echo pkgbuild >aur/vmchamp-bin/PKGBUILD
	echo srcinfo >aur/vmchamp-bin/.SRCINFO
	;;
esac
exit 0
`

type sandbox struct {
	repo, bin, log string
	key            testReleaseKey
}

// newSandbox: a repo with release.sh and the Dockerfile, stubs that pass
// the preflight, and a bin folder of real tools without those in leave.
func newSandbox(t *testing.T, leave ...string) *sandbox {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("release.sh runs on Linux")
	}
	d := t.TempDir()
	s := &sandbox{repo: filepath.Join(d, "repo"), bin: filepath.Join(d, "bin"), log: filepath.Join(d, "docker.log"), key: releaseKey(t)}
	if err := os.MkdirAll(s.bin, 0o755); err != nil {
		t.Fatal(err)
	}
outer:
	for _, n := range realTools {
		for _, l := range leave {
			if n == l {
				continue outer
			}
		}
		p, err := exec.LookPath(n)
		if err != nil {
			t.Skipf("no %s here", n)
		}
		if err := os.Symlink(p, filepath.Join(s.bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	r := s.repo
	for _, f := range []string{"release.sh", "release/Dockerfile", "changelog.sh"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(r, "tools", f), string(b), 0o755)
	}
	gomod, err := os.ReadFile("../go.mod")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r, "go.mod"), string(gomod), 0o644)
	write(t, filepath.Join(r, "internal/upgrade/release.go"), "package upgrade\n\nvar releaseKey = \""+s.key.pubLine+"\"\n", 0o644)
	write(t, filepath.Join(r, "CHANGELOG.md"), "# Changelog\n\n## Unreleased\n\n- a change\n", 0o644)
	write(t, filepath.Join(r, "RELEASE-NOTES.md"), "# Release notes\n\n## Unreleased\n\n### Try it\n\n- the notes of 9.9.9\n", 0o644)
	sum := strings.Repeat("ab", 32)
	write(t, filepath.Join(r, "tools/qemu-static/vmassets-amd64.sha256"), sum+"  vmassets-amd64.tar.xz\n", 0o644)
	vsum := strings.Repeat("cd", 32)
	write(t, filepath.Join(r, "tools/viewer-static/viewer-amd64.sha256"), vsum+"  viewer-amd64.tar.xz\n", 0o644)
	dsum := strings.Repeat("ef", 32)
	write(t, filepath.Join(r, "tools/vmassets-darwin/vmassets-darwin-arm64.sha256"), dsum+"  vmassets-darwin-arm64.tar.xz\n", 0o644)
	tsum := strings.Repeat("a1", 32)
	write(t, filepath.Join(r, "tools/qemu-static/vmassets-tcg-arm64.sha256"), tsum+"  vmassets-tcg-arm64.tar.xz\n", 0o644)
	for f, b := range map[string]string{"view.c": "int main(void) { return 0; }\n", "view.h": "#define VIEW 1\n"} {
		write(t, filepath.Join(r, "tools/gpuview", f), b, 0o644)
	}
	ss, err := os.ReadFile("vmassets-darwin/source-sum.sh")
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(r, "tools/vmassets-darwin/source-sum.sh"), string(ss), 0o755)
	gpuviewRecords(t, r)
	cache := filepath.Join(d, "cache")
	write(t, filepath.Join(r, "tools/vmassets.sh"), `#!/bin/sh
c=`+cache+` s=`+sum+` plan=${FAKE_PLAN:-cache abababab… · cached}
if [ "$1" = --viewer ]; then
	shift
	c=`+cache+`/viewer s=`+vsum+` plan=${FAKE_VIEWER_PLAN:-cache cdcdcdcd… · cached}
fi
[ "$2" != darwin-arm64 ] || s=`+dsum+` plan=${FAKE_DARWIN_PLAN:-cache efefefef… · cached}
[ "$2" != tcg-arm64 ] && [ "${3:-}" != tcg-arm64 ] || s=`+tsum+` plan=${FAKE_TCG_PLAN:-cache a1a1a1a1… · cached}
case $1 in
plan) echo "$plan" ;;
get) mkdir -p $c && echo bundle >$c/$s.tar.xz ;;
cache) echo $c ;;
esac
`, 0o755)
	// --pack writes a tarball (the real one: repo_linux_test.go).
	write(t, filepath.Join(r, "tools/repo.sh"), `#!/bin/sh
echo "fake repo.sh $* (SOURCE_DATE_EPOCH=${SOURCE_DATE_EPOCH:-})"
[ "$1" != --pack ] || { mkdir -p "build/release/$2" && echo site >"build/release/$2/vmchamp-repo-$2.tar.gz"; }
`, 0o755)
	write(t, filepath.Join(r, ".gitignore"), "build/\n", 0o644)
	s.fake("docker", fakeDocker)
	s.fake("curl", "#!/bin/sh\nexit 6\n")
	s.git(t, "init", "-q")
	s.git(t, "add", "-A")
	s.git(t, "commit", "-q", "-m", "init")
	return s
}

// gpuviewRecords writes the records of repo's tools/gpuview as the
// builds do: the viewer bundle's gpuview-src lines (stage gpuview), the
// macOS bundle's source sum (tools/vmassets-darwin/source-sum.sh gpuview:
// no tests; the sandbox has no Linux-only files).
func gpuviewRecords(t *testing.T, repo string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(repo, "tools/gpuview/*"))
	if err != nil {
		t.Fatal(err)
	}
	var lines string
	all := sha256.New()
	for _, n := range names { // sorted, as LC_ALL=C sort
		b, err := os.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		h := sha256.Sum256(b)
		lines += "gpuview-src " + filepath.Base(n) + " sha256:" + hex.EncodeToString(h[:]) + "\n"
		if base := filepath.Base(n); !strings.HasSuffix(base, "_test.c") {
			all.Write([]byte("tools/gpuview/" + base + "\n"))
			all.Write(b)
		}
	}
	write(t, filepath.Join(repo, "tools/viewer-static/viewer-amd64.versions"), "sdl3 3.4.22\n"+lines+"gpuview links libm.so.6 libc.so.6\n", 0o644)
	write(t, filepath.Join(repo, "tools/vmassets-darwin/vmassets-darwin-arm64.versions"),
		"sdl3 3.4.22\nvmchamp-gpuview source sha256:"+hex.EncodeToString(all.Sum(nil))+"\nrustc 1.100.1\n", 0o644)
}

// tagged makes the tag as release.sh would: Unreleased of CHANGELOG.md
// and RELEASE-NOTES.md become TAG, committed, tagged.
func (s *sandbox) tagged(t *testing.T, tag string) {
	t.Helper()
	for _, f := range []string{"CHANGELOG.md", "RELEASE-NOTES.md"} {
		c := exec.Command("tools/changelog.sh", "release", tag)
		c.Dir, c.Env = s.repo, append(os.Environ(), "CHANGELOG="+f)
		if b, err := c.CombinedOutput(); err != nil {
			t.Fatalf("changelog.sh release %s: %v\n%s", f, err, b)
		}
	}
	s.git(t, "commit", "-q", "-am", "notes "+tag)
	s.git(t, "tag", "-a", tag, "-m", tag)
}

func (s *sandbox) fake(name, content string) {
	_ = os.WriteFile(filepath.Join(s.bin, name), []byte(content), 0o755)
}

func (s *sandbox) env(extra []string) []string {
	home := filepath.Join(filepath.Dir(s.repo), "home")
	return append([]string{
		"PATH=" + s.bin, "HOME=" + home, "LC_ALL=C", "TMPDIR=" + filepath.Dir(s.repo),
		"FAKE_DOCKER_LOG=" + s.log, "FAKE_MINISIG=" + s.key.minisig, "VMCHAMP_RELEASE_VIA=workvm.test",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
	}, extra...)
}

func (s *sandbox) git(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(nil)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// run runs release.sh with stdin /dev/null (no terminal).
func (s *sandbox) run(t *testing.T, extra []string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.repo, "tools/release.sh"), args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(extra)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (s *sandbox) start(t *testing.T, extra []string, args ...string) *started {
	t.Helper()
	cmd := exec.Command(filepath.Join(s.repo, "tools/release.sh"), args...)
	cmd.Dir = s.repo
	cmd.Env = s.env(extra)
	return startCmd(t, cmd)
}

func (s *sandbox) dockerLog(t *testing.T) string {
	t.Helper()
	b, _ := os.ReadFile(s.log)
	return string(b)
}

// untouched: no tag, no new commit, nothing built.
func (s *sandbox) untouched(t *testing.T) {
	t.Helper()
	if tags := s.git(t, "tag", "-l"); tags != "" {
		t.Errorf("tagged: %s", tags)
	}
	if n := strings.TrimSpace(s.git(t, "rev-list", "--count", "HEAD")); n != "1" {
		t.Errorf("%s commits", n)
	}
	if strings.Contains(s.dockerLog(t), "--target out") {
		t.Error("the release was built")
	}
}

func TestReleaseNoDocker(t *testing.T) {
	s := newSandbox(t)
	_ = os.Remove(filepath.Join(s.bin, "docker"))
	out, err := s.run(t, nil, "--dry-run", "v9.9.9")
	mustFail(t, out, err, "missing: docker (a release needs git, docker with buildx and curl here; nothing done)")
	s = newSandbox(t)
	out, err = s.run(t, []string{"FAKE_DOCKER_DOWN=1"}, "--dry-run", "v9.9.9")
	mustFail(t, out, err, "docker does not answer")
	s.untouched(t)
}

// Without a terminal: "go on?" names --yes; the repos need none (no
// password here: the repo key signs on your machine); --dry-run asks
// nothing and builds nothing.
func TestReleaseNoTerminal(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, nil, "--no-repo", "v9.9.9")
	mustFail(t, out, err, "release v9.9.9", "go on? · no terminal to answer: pass --yes")
	s.untouched(t)
	out, err = s.run(t, nil, "--dry-run", "v9.9.9")
	if err != nil || strings.Contains(out, "--yes") || strings.Contains(out, "--no-repo") || !strings.Contains(out, "checks     THIRD-PARTY.md, THIRD-PARTY-GO.txt current") ||
		!strings.Contains(out, "repos      apt and dnf, built in container vmchamp-release-sign (no network), signed on your machine (gpg: the rpm headers, then InRelease and repomd.xml.asc)") {
		t.Errorf("--dry-run: %v\n%s", err, out)
	}
	s.untouched(t)
	if !strings.Contains(s.dockerLog(t), "--target check") {
		t.Error("the preflight did not run the stage check")
	}
}

// The stage check (THIRD-PARTY files) fails the preflight, before any tag.
func TestReleaseCheckFails(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, []string{"FAKE_CHECK=fail"}, "--yes", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "the checks in the build container failed", "THIRD-PARTY-GO.txt is stale")
	s.untouched(t)
}

// A release never builds the macOS bundle (only a Mac can): one that is
// not here and no release has stops the preflight, before any tag.
func TestReleaseNoDarwinBundle(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, []string{"FAKE_DARWIN_PLAN=build efefefef… · new: no release has it; built here (on a Mac)"}, "--yes", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "the macOS bundle efefefef… is not here and no release has it",
		"build it on a Mac (tools/vmassets-darwin/build.sh), then here: VMASSETS_URL=file://<its out folder> tools/vmassets.sh get darwin-arm64")
	s.untouched(t)
}

// A patch no recorded bundle has (a security fix, say) stops the preflight:
// libvncclient's stops both bundles that link it.
func TestReleasePatchesStale(t *testing.T) {
	s := newSandbox(t)
	write(t, filepath.Join(s.repo, "tools/qemu-static/patches/virglrenderer-x.patch"), "x\n", 0o644)
	write(t, filepath.Join(s.repo, "tools/viewer-static/patches/libvncclient-x.patch"), "x\n", 0o644)
	s.git(t, "add", "-A")
	s.git(t, "commit", "-q", "-m", "patches")
	out, err := s.run(t, nil, "--yes", "--no-repo", "v9.9.9")
	mustFail(t, out, err,
		"error: tools/qemu-static/patches differs from what tools/qemu-static/vmassets-amd64.versions records: the bundle is stale",
		"error: tools/viewer-static/patches differs from what tools/viewer-static/viewer-amd64.versions records: the bundle is stale",
		"the macOS bundle is stale")
	if tags := s.git(t, "tag", "-l"); tags != "" {
		t.Errorf("tagged: %s", tags)
	}
}

// A tools/gpuview other than the one the viewer and macOS bundles record
// stops the preflight, naming the rebuild of each, before any tag.
func TestReleaseGpuviewStale(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9")
	if err != nil || !strings.Contains(out, "  gpuview    tools/gpuview as the viewer and macOS bundles record\n") {
		t.Errorf("current: %v\n%s", err, out)
	}
	// A test source is in the viewer record only (source-sum.sh leaves tests out).
	write(t, filepath.Join(s.repo, "tools/gpuview/view_test.c"), "int main(void) { return 0; }\n", 0o644)
	s.git(t, "add", "-A")
	s.git(t, "commit", "-q", "-m", "a test")
	out, err = s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "gpuview    tools/gpuview changed: the viewer bundle stale",
		"error: tools/gpuview differs from what tools/viewer-static/viewer-amd64.versions records: the viewer bundle is stale",
		"  VIEWER_UPDATE=1 tools/viewer-static/build.sh amd64, then commit tools/viewer-static/viewer-amd64.versions and its .sha256")
	if strings.Contains(out, "macOS bundle is stale") {
		t.Errorf("the macOS bundle has no tests in its sum:\n%s", out)
	}
	write(t, filepath.Join(s.repo, "tools/gpuview/view.c"), "int main(void) { return 1; }\n", 0o644)
	s.git(t, "commit", "-q", "-am", "a change")
	out, err = s.run(t, nil, "--yes", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "gpuview    tools/gpuview changed: the viewer bundle and the macOS bundle stale",
		"error: tools/gpuview differs from what tools/vmassets-darwin/vmassets-darwin-arm64.versions records: the macOS bundle is stale",
		"  VMASSETS_UPDATE=1 tools/vmassets-darwin/build.sh on the Mac, then commit tools/vmassets-darwin/vmassets-darwin-arm64.versions and its .sha256")
	if tags := s.git(t, "tag", "-l"); tags != "" {
		t.Errorf("tagged: %s", tags)
	}
	if strings.Contains(s.dockerLog(t), "--target out") {
		t.Error("the release was built")
	}
	// Recorded again: current.
	gpuviewRecords(t, s.repo)
	s.git(t, "commit", "-q", "-am", "rebuilt")
	if out, err := s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9"); err != nil || !strings.Contains(out, "tools/gpuview as the viewer and macOS bundles record") {
		t.Errorf("rebuilt: %v\n%s", err, out)
	}
}

// rpm has no "-" in a version; go.mod's Go must be the Dockerfile's.
func TestReleasePreflightRefuses(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9-rc-1")
	mustFail(t, out, err, "v9.9.9-rc-1 has a \"-\" in its pre-release", "use dots: v9.9.9-rc.1")
	df := filepath.Join(s.repo, "tools/release/Dockerfile")
	b, _ := os.ReadFile(df)
	write(t, df, strings.Replace(string(b), "\nARG GO_VERSION=", "\nARG GO_VERSION=1.0.", 1), 0o644)
	s.git(t, "commit", "-q", "-am", "old go")
	out, err = s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "go.mod wants go ", "tools/release/Dockerfile has GO_VERSION=1.0.")
	write(t, filepath.Join(s.repo, "untracked"), "x", 0o644)
	out, err = s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "the tree has 1 changed or untracked files")
	if err := os.Remove(filepath.Join(s.repo, "untracked")); err != nil {
		t.Fatal(err)
	}
	// The release notes: written by hand, not empty.
	write(t, filepath.Join(s.repo, "RELEASE-NOTES.md"), "# Release notes\n\n## Unreleased\n\n", 0o644)
	s.git(t, "commit", "-q", "-am", "empty notes")
	out, err = s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "RELEASE-NOTES.md has no \"## Unreleased\" with text", "write the release's notes there")
}

// The values in the commands printed for the maintainer's shell: a
// branch or ssh name a shell would read (x$(cmd), a;b, an option) is
// refused before anything is tagged.
func TestReleaseHostCommandValues(t *testing.T) {
	s := newSandbox(t)
	s.git(t, "checkout", "-q", "-b", "x$(touch${IFS}PWNED)")
	out, err := s.run(t, nil, "--dry-run", "--no-repo", "v9.9.9")
	mustFail(t, out, err, `the branch "x$(touch${IFS}PWNED)" has characters a shell reads`, "use only letters, digits and ._/:@+=- (not first: -)")
	s.untouched(t)
	s.git(t, "checkout", "-q", "-b", "fine/branch-1.2")
	out, err = s.run(t, []string{"VMCHAMP_RELEASE_VIA=-oProxyCommand=sh"}, "--dry-run", "--no-repo", "v9.9.9")
	mustFail(t, out, err, `the VMCHAMP_RELEASE_VIA "-oProxyCommand=sh" has characters`)
	if strings.Contains(out, "the branch") {
		t.Errorf("fine/branch-1.2 refused:\n%s", out)
	}
	out, err = s.run(t, []string{"VMCHAMP_RELEASE_VIA=me@workvm.test"}, "--dry-run", "--no-repo", "v9.9.9")
	if err != nil {
		t.Errorf("a plain branch and ssh name: %v\n%s", err, out)
	}
	gone(t, filepath.Join(s.repo, "PWNED"))
}

// The whole run: tag, the build of the tag, the commands for the
// signature, a bad signature moved aside, the good one taken, the
// commands to publish. No repos (--no-repo).
func TestReleaseSignature(t *testing.T) {
	s := newSandbox(t)
	r := s.start(t, nil, "--yes", "--no-repo", "--sig-wait", "60", "v9.9.9")
	sums := filepath.Join(s.repo, "build/release/v9.9.9/SHA256SUMS")
	r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2 (at most 60 s")
	out := r.out.String()
	for _, w := range []string{
		"tagged v9.9.9 at HEAD",
		"scp -- 'workvm.test:" + s.repo + "/build/release/v9.9.9/SHA256SUMS' ./SHA256SUMS\n",
		"scp -- SHA256SUMS.minisig2 'workvm.test:" + s.repo + "/build/release/v9.9.9/'\n    )\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q:\n%s", w, out)
		}
	}
	// Signed for another version: refused, moved aside, waited on.
	sign(t, s.key.key, sums, "vmchamp 9.9.8", "")
	r.waitFor(t, "SHA256SUMS.minisig2 does not verify, moved to build/release/v9.9.9/SHA256SUMS.minisig2.bad1")
	there(t, sums+".minisig2.bad1")
	sign(t, s.key.key, sums, "vmchamp 9.9.9", "")
	if err := r.wait(t); err != nil {
		t.Fatalf("release.sh: %v\n%s", err, r.out)
	}
	out = r.out.String()
	t.Log(out)
	for _, w := range []string{
		"signed by key", `trusted comment "vmchamp 9.9.9"`,
		"release v9.9.9 in build/release/v9.9.9",
		"gh release create v9.9.9 --repo wubbl0rz/VmChamp --verify-tag",
		"\n      scp -r 'workvm.test:" + s.repo + "/build/release/v9.9.9' \"$d/\"\n      cd \"$d/v9.9.9\"\n      gh release create v9.9.9",
		"--notes-file NOTES.md \\\n        vmchamp-linux-amd64 \\\n", "\n        SHA256SUMS.minisig2 \\\n", "\n        vmchamp-9.9.9-1.x86_64.rpm\n    )\n",
		"git tag -a v9.9.9 ",
		"\n\n    git push 'origin' '" + strings.TrimSpace(s.git(t, "branch", "--show-current")) + "' v9.9.9\n\n",
		"\n      git clone ssh://aur@aur.archlinux.org/vmchamp-bin.git \"$d\"\n      scp 'workvm.test:" + s.repo + "/build/release/v9.9.9/aur/vmchamp-bin/PKGBUILD' \\\n        'workvm.test:" + s.repo + "/build/release/v9.9.9/aur/vmchamp-bin/.SRCINFO' \"$d/\"\n",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q", w)
		}
	}
	if strings.Contains(out, "vmchamp-repo-") || strings.Contains(out, "GitHub Pages") {
		t.Error("--no-repo, but the repos' tarball or Pages")
	}
	if strings.Contains(out, "in the project folder on the host") {
		t.Error("the project folder's command, but no vmchamp-info says it is shared")
	}
	gone(t, sums+".minisig2.bad1")
	notes, err := os.ReadFile(filepath.Join(s.repo, "build/release/v9.9.9/NOTES.md"))
	if err != nil {
		t.Fatal(err)
	}
	if w := "### Try it\n\n- the notes of 9.9.9\n\n---\n\nAll changes: [CHANGELOG.md](https://github.com/wubbl0rz/VmChamp/blob/v9.9.9/CHANGELOG.md)\n"; string(notes) != w {
		t.Errorf("NOTES.md:\n%s\nwant:\n%s", notes, w)
	}
	// Unreleased became v9.9.9 in the tagged commit.
	if b, err := exec.Command("git", "-C", s.repo, "show", "v9.9.9:RELEASE-NOTES.md").Output(); err != nil || !strings.Contains(string(b), "## Unreleased\n\n## v9.9.9 — ") {
		t.Errorf("v9.9.9:RELEASE-NOTES.md: %q, %v", b, err)
	}
	log := s.dockerLog(t)
	for _, w := range []string{
		"--target out --pull --no-cache-filter go,packages,repotools --build-arg VERSION=9.9.9 --build-arg SOURCE_DATE_EPOCH=",
		"--build-arg BUNDLE_FROM=recorded --build-arg VIEWER_FROM=recorded --build-context bundlectx=" + s.repo + "/build/.bundlectx.",
		"--output type=local,dest=build/release/v9.9.9 -",
		"--target repotools --no-cache-filter repotools --load -t vmchamp-release-repotools",
		"run --rm --network none -v " + s.repo + "/build/release/v9.9.9:/r:ro vmchamp-release-repotools minisig verify",
	} {
		if !strings.Contains(log, w) {
			t.Errorf("docker log lacks %q:\n%s", w, log)
		}
	}
	// The context is the tag's tree: the files git has, nothing of build/.
	ctx, _ := os.ReadFile(s.log + ".context.out")
	if !strings.Contains(string(ctx), "tools/release.sh\n") || strings.Contains(string(ctx), "build/") {
		t.Errorf("the context:\n%s", ctx)
	}
	if m, _ := filepath.Glob(filepath.Join(s.repo, "build/.bundlectx.*")); len(m) != 0 {
		t.Errorf("the bundle's context is left: %v", m)
	}
}

// Only the release key's signature counts: another key's is moved
// aside, and the wait ends without one.
func TestReleaseSignatureOtherKey(t *testing.T) {
	s := newSandbox(t)
	s.tagged(t, "v9.9.9")
	r := s.start(t, nil, "--yes", "--no-repo", "--sig-wait", "6")
	r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2")
	other := releaseKeyOther(t)
	sign(t, other, filepath.Join(s.repo, "build/release/v9.9.9/SHA256SUMS"), "vmchamp 9.9.9", "")
	err := r.wait(t)
	mustFail(t, r.out.String(), err, "signed with another key", "moved to build/release/v9.9.9/SHA256SUMS.minisig2.bad1",
		"no good build/release/v9.9.9/SHA256SUMS.minisig2 after 6 s")
}

// A failed build stops it (the tag stays) and leaves no bundle context.
func TestReleaseBuildFails(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, []string{"FAKE_BUILD=fail"}, "--yes", "--no-repo", "v9.9.9")
	mustFail(t, out, err, "fake build: failed", "the build failed (above); the tag v9.9.9 stays: run it again")
	if tags := s.git(t, "tag", "-l"); tags != "v9.9.9\n" {
		t.Errorf("tags: %q", tags)
	}
	if m, _ := filepath.Glob(filepath.Join(s.repo, "build/.bundlectx.*")); len(m) != 0 {
		t.Errorf("the bundle's context is left: %v", m)
	}
}

// The repos, without a terminal: the packages fetched here, the signing
// container without network and without any key (no tmpfs for one, no
// terminal), told where your machine finds the files, removed on
// success and on failure. "signed" is in a folder the host shares (a
// vmchamp-info that says so): still no line that signs in it.
func TestReleaseSigningContainer(t *testing.T) {
	for _, c := range []struct {
		name, exec string
		ok         bool
	}{{"signed", "0", true}, {"failed", "1", false}} {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t)
			s.tagged(t, "v9.9.9")
			if c.ok {
				write(t, filepath.Join(s.bin, "vmchamp-info"), "#!/bin/sh\ncat <<'EOF'\n  \"mounts\": [\n    {\n      \"guest\": \""+filepath.Dir(s.repo)+"\"\n    }\n  ],\nEOF\n", 0o755)
			}
			r := s.start(t, []string{"FAKE_EXEC=" + c.exec}, "--yes", "--sig-wait", "60")
			r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2")
			if strings.Contains(r.out.String(), "in the project folder on the host") {
				t.Errorf("a line that signs in the shared folder:\n%s", r.out)
			}
			sign(t, s.key.key, filepath.Join(s.repo, "build/release/v9.9.9/SHA256SUMS"), "vmchamp 9.9.9", "")
			err := r.wait(t)
			out := r.out.String()
			t.Log(out)
			if c.ok != (err == nil) {
				t.Fatalf("release.sh: %v", err)
			}
			if !strings.Contains(out, "fake repo.sh --fetch") {
				t.Error("no repo.sh --fetch")
			}
			if c.ok {
				for _, w := range []string{
					"removed the signing container vmchamp-release-sign",
					"fake repo.sh --pack v9.9.9 (SOURCE_DATE_EPOCH=1",
					"  vmchamp-repo-v9.9.9.tar.gz (",
					"        vmchamp_9.9.9_amd64.deb \\\n        vmchamp-9.9.9-1.x86_64.rpm \\\n        vmchamp-repo-v9.9.9.tar.gz\n    )\n",
					"GitHub Pages publishes vmchamp-repo-v9.9.9.tar.gz itself on \"release published\" (.github/workflows/pages.yml; once: Settings, Pages, Source: GitHub Actions)",
				} {
					if !strings.Contains(out, w) {
						t.Errorf("output lacks %q", w)
					}
				}
				if strings.Contains(out, "gh-pages") {
					t.Error("the gh-pages commands")
				}
			}
			if !c.ok && strings.Contains(out, "--pack") {
				t.Error("packed without a signed site")
			}
			if !c.ok && !strings.Contains(out, "the repos were not signed") {
				t.Error("no error")
			}
			if !strings.Contains(out, "repo.sh --sign ran") {
				t.Errorf("exec's output not there: %q", out)
			}
			log := s.dockerLog(t)
			run := "run -d --name vmchamp-release-sign --network none --read-only --cap-drop ALL --security-opt no-new-privileges --tmpfs /tmp:mode=1777,noexec,nosuid,size=256m --user "
			i := strings.Index(log, run)
			if i < 0 || !strings.Contains(log, "/build:/src/build") || strings.Contains(log, "/run/vmchamp-release") || strings.Contains(log, "exec -it") || strings.Contains(log, "exec -i ") {
				t.Fatalf("no signing container as wanted:\n%s", log)
			}
			e := strings.Index(log, "exec -e VMCHAMP_REPO_VIA=workvm.test -e VMCHAMP_REPO_DIR="+s.repo+" vmchamp-release-sign tools/repo.sh --sign --sig-wait 60\n")
			if e < i {
				t.Fatalf("no exec of repo.sh --sign after the start:\n%s", log)
			}
			// The Pages workflow's check, here before publishing.
			if got := strings.Contains(log[e:], "tools/pages-check.sh \"$1\" /tmp/rel /tmp/site sh v9.9.9"); got != c.ok {
				t.Errorf("pages-check.sh ran: %v, want %v\n%s", got, c.ok, log)
			}
			if !strings.Contains(log[e:], "rm -f vmchamp-release-sign") {
				t.Errorf("the signing container was not removed after the exec:\n%s", log)
			}
		})
	}
}

// A site the Pages workflow would refuse ends the release before the
// commands that publish it.
func TestReleasePagesRefused(t *testing.T) {
	s := newSandbox(t)
	s.tagged(t, "v9.9.9")
	r := s.start(t, []string{"FAKE_PAGES=1"}, "--yes", "--sig-wait", "60")
	r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2")
	sign(t, s.key.key, filepath.Join(s.repo, "build/release/v9.9.9/SHA256SUMS"), "vmchamp 9.9.9", "")
	err := r.wait(t)
	mustFail(t, r.out.String(), err, "GitHub Pages would refuse the apt and dnf repos (above): nothing is published yet")
	if strings.Contains(r.out.String(), "gh release create") {
		t.Errorf("publish commands printed:\n%s", r.out)
	}
}

// --test builds the stage test of HEAD, nothing else.
func TestReleaseTestTarget(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, nil, "--test")
	if err != nil || !strings.Contains(out, "the tests passed") || !strings.Contains(s.dockerLog(t), "--target test --no-cache-filter test --output type=cacheonly -") {
		t.Fatalf("--test: %v\n%s\n%s", err, out, s.dockerLog(t))
	}
	s.untouched(t)
}

// buildx refuses --no-cache with --no-cache-filter: with --no-cache in
// VMCHAMP_RELEASE_BUILD_FLAGS the filter is left out.
func TestReleaseNoCache(t *testing.T) {
	s := newSandbox(t)
	out, err := s.run(t, []string{"VMCHAMP_RELEASE_BUILD_FLAGS=--no-cache --progress plain"}, "--test")
	log := s.dockerLog(t)
	if err != nil || !strings.Contains(log, "--target test --no-cache --progress plain --output type=cacheonly -") || strings.Contains(log, "--no-cache-filter") {
		t.Fatalf("--test: %v\n%s\n%s", err, out, log)
	}
}

// Ctrl+C (INT), TERM and HUP while it waits for the signature end it;
// the signing container is removed (the trap), nothing is left.
func TestReleaseSignal(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP} {
		t.Run(sig.String(), func(t *testing.T) {
			s := newSandbox(t)
			s.tagged(t, "v9.9.9")
			r := s.start(t, nil, "--yes", "--no-repo")
			r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2")
			time.Sleep(300 * time.Millisecond)
			if err := r.cmd.Process.Signal(sig); err != nil {
				t.Fatal(err)
			}
			if err := r.wait(t); err == nil {
				t.Fatal("release.sh went through")
			}
			if !strings.Contains(s.dockerLog(t), "rm -f vmchamp-release-sign") {
				t.Error("no docker rm -f on exit")
			}
		})
	}
}
