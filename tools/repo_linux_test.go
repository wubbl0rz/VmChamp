package tools

// Tests of tools/repo.sh with the real tools (gpg, apt-ftparchive,
// createrepo_c, rpmsign, nfpm; skipped where one is missing), a
// throwaway repo key and a throwaway release key (signatures made in
// Go; minisig built with that key compiled in, as the repotools image
// has one built with the real key), in a temp git repo. No gpg here uses
// ~/.gnupg: each has its own GNUPGHOME in a temp dir.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/minisign"
)

// repoTools are what a full repo.sh run needs.
var repoTools = []string{"gpg", "gpgconf", "apt-ftparchive", "createrepo_c", "rpmsign", "rpmkeys", "nfpm", "curl", "git"}

type repoBox struct {
	dir, repo, keydir string
	rel               testReleaseKey
	fpr               string
	secret            string // the repo key's secret, armored
	env               []string
	// bins: a real vmchamp per version, else a script that prints it.
	bins map[string]string
}

func needRepoTools(t *testing.T) {
	t.Helper()
	for _, n := range repoTools {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("no %s here", n)
		}
	}
	// A mise shim without a version set is no nfpm.
	if err := exec.Command("nfpm", "--version").Run(); err != nil {
		t.Skipf("nfpm does not run here: %v", err)
	}
}

func runIn(t *testing.T, dir string, env []string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return string(out)
}

// gpgHome: the environment of a gpg with its own home, whose agent is
// stopped and its socket folder (in /run/user/<uid>/gnupg) removed at
// the end.
func gpgHome(t *testing.T, home string) []string {
	t.Helper()
	env := append(os.Environ(), "GNUPGHOME="+home)
	t.Cleanup(func() {
		for _, args := range [][]string{{"--kill", "all"}, {"--remove-socketdir"}} {
			c := exec.Command("gpgconf", args...)
			c.Env = env
			_ = c.Run()
		}
		_ = os.RemoveAll(home)
	})
	return env
}

// gpgKey makes an Ed25519 signing key without password in its own
// GNUPGHOME and returns its fingerprint, public and secret key.
func gpgKey(t *testing.T, name string) (fpr, pub, sec string) {
	t.Helper()
	home, err := os.MkdirTemp("", "gpg")
	if err != nil {
		t.Fatal(err)
	}
	env := gpgHome(t, home)
	runIn(t, home, env, "gpg", "--batch", "--quiet", "--passphrase", "", "--quick-gen-key", name, "ed25519", "sign", "never")
	for _, l := range strings.Split(runIn(t, home, env, "gpg", "--batch", "--with-colons", "--list-keys"), "\n") {
		if f := strings.Split(l, ":"); f[0] == "fpr" && fpr == "" {
			fpr = f[9]
		}
	}
	pub = runIn(t, home, env, "gpg", "--batch", "--armor", "--export", fpr)
	sec = runIn(t, home, env, "gpg", "--batch", "--armor", "--export-secret-keys", fpr)
	return fpr, pub, sec
}

func newRepoBox(t *testing.T) *repoBox {
	t.Helper()
	if _, err := os.Stat("/proc/self"); err != nil {
		t.Skip("repo.sh runs on Linux")
	}
	needRepoTools(t)
	d := t.TempDir()
	b := &repoBox{dir: d, repo: filepath.Join(d, "repo"), keydir: filepath.Join(tmpfsDir(t), "vmchamp-release"), rel: releaseKey(t)}
	if err := os.Mkdir(b.keydir, 0o700); err != nil {
		t.Fatal(err)
	}
	// minisig on PATH, as in the repotools image.
	bin := filepath.Join(d, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b.rel.minisig, filepath.Join(bin, "minisig")); err != nil {
		t.Fatal(err)
	}
	b.env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "HOME="+filepath.Join(d, "home"), "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"VMCHAMP_RELEASES=file://"+filepath.Join(d, "github"), "GNUPGHOME="+filepath.Join(d, "no-gnupg"),
		"VMCHAMP_REPO_KEYDIR="+b.keydir)
	var pubKey string
	b.fpr, pubKey, b.secret = gpgKey(t, "vmchamp repo test key")
	r := b.repo
	for _, f := range []string{"repo.sh", "repo-site.sh", "pages-check.sh"} {
		script, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(r, "tools", f), string(script), 0o755)
	}
	write(t, filepath.Join(r, "tools/repo-key.pub.asc"), pubKey, 0o644)
	write(t, filepath.Join(r, ".gitignore"), "build/\n", 0o644)
	runIn(t, r, b.env, "git", "init", "-q")
	runIn(t, r, b.env, "git", "add", "-A")
	runIn(t, r, b.env, "git", "commit", "-q", "-m", "init")
	return b
}

// release makes v's packages (nfpm, tools/nfpm.yaml) with a vmchamp
// that prints its version, and SHA256SUMS signed with key (the release
// key if nil) for comment ("vmchamp <v>" if ""). Into build/release/v<v>
// (local) or the fake GitHub; tagged.
func (b *repoBox) release(t *testing.T, v string, local bool, key *minisign.SecretKey, comment string) {
	t.Helper()
	stage := filepath.Join(b.dir, "stage-"+v)
	write(t, filepath.Join(stage, "vmchamp"), "#!/bin/sh\necho \"vmchamp "+v+"\"\n", 0o755)
	for _, f := range []string{"vmchamp.bash", "_vmchamp", "vmchamp.fish", "LICENSE", "THIRD-PARTY.md", "THIRD-PARTY-GO.txt"} {
		write(t, filepath.Join(stage, f), f+"\n", 0o644)
	}
	// The man pages, as the stage packages has them (gzip -n).
	for _, f := range []string{"man/man1/vmchamp.1.gz", "man/man7/vmchamp-guide.7.gz"} {
		write(t, filepath.Join(stage, f), "\x1f\x8b\x08\x00\x00\x00\x00\x00\x02\x03\x03\x00\x00\x00\x00\x00\x00\x00\x00\x00", 0o644)
	}
	if bin := b.bins[v]; bin != "" {
		// As the release Dockerfile's stage packages stages it.
		runIn(t, stage, nil, "cp", bin, "vmchamp")
		for sh, f := range map[string]string{"bash": "vmchamp.bash", "zsh": "_vmchamp", "fish": "vmchamp.fish"} {
			write(t, filepath.Join(stage, f), runIn(t, stage, nil, "./vmchamp", "completion", sh, "--path", "/usr/bin/vmchamp"), 0o644)
		}
	}
	conf, _ := filepath.Abs("nfpm.yaml")
	out := filepath.Join(b.dir, "github", "v"+v)
	if local {
		out = filepath.Join(b.repo, "build/release", "v"+v)
	}
	_ = os.MkdirAll(out, 0o755)
	env := append(os.Environ(), "VMCHAMP_VERSION="+v)
	deb, rpm := "vmchamp_"+v+"_amd64.deb", "vmchamp-"+v+"-1.x86_64.rpm"
	runIn(t, stage, env, "nfpm", "package", "-f", conf, "-p", "deb", "-t", filepath.Join(out, deb))
	runIn(t, stage, env, "nfpm", "package", "-f", conf, "-p", "rpm", "-t", filepath.Join(out, rpm))
	sums := runIn(t, out, nil, "/usr/bin/env", "sha256sum", deb, rpm)
	write(t, filepath.Join(out, "SHA256SUMS"), "0000000000000000000000000000000000000000000000000000000000000000  vmchamp-linux-amd64\n"+sums, 0o644)
	k := b.rel.key
	if key != nil {
		k = *key
	}
	if comment == "" {
		comment = "vmchamp " + v
	}
	sign(t, k, filepath.Join(out, "SHA256SUMS"), comment, "")
	runIn(t, b.repo, b.env, "git", "tag", "v"+v)
}

func (b *repoBox) key() string { return filepath.Join(b.keydir, "repo-key.asc") }

func (b *repoBox) start(t *testing.T, extra []string, args ...string) *started {
	t.Helper()
	cmd := exec.Command(filepath.Join(b.repo, "tools/repo.sh"), args...)
	cmd.Dir = b.repo
	cmd.Env = append(append([]string{}, b.env...), extra...)
	return startCmd(t, cmd)
}

func (b *repoBox) run(t *testing.T, extra []string, args ...string) (string, error) {
	t.Helper()
	r := b.start(t, extra, args...)
	err := r.wait(t)
	return r.out.String(), err
}

func (b *repoBox) fetch(t *testing.T, args ...string) string {
	t.Helper()
	out, err := b.run(t, nil, append([]string{"--fetch"}, args...)...)
	if err != nil {
		t.Fatalf("repo.sh --fetch: %v\n%s", err, out)
	}
	return out
}

// The site of the newest 3 releases, two of them local and one from
// GitHub, signed with the repo key, which is gone afterwards.
func TestRepoSite(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "0.9.0", false, nil, "")
	b.release(t, "1.0.0-beta.1", false, nil, "")
	b.release(t, "1.0.0-beta.2", true, nil, "")
	b.release(t, "1.0.0", true, nil, "")
	out := b.fetch(t)
	if !strings.Contains(out, "versions   1.0.0 (build/release), 1.0.0-beta.2 (build/release), 1.0.0-beta.1 (GitHub) (keep 3)") {
		t.Errorf("--fetch:\n%s", out)
	}
	key := b.key()
	r := b.start(t, []string{"VMCHAMP_REPO_KEY_HINT=gpg --export-secret-keys @FPR@ | ssh x"}, "--sign", "--url", "https://example.test/vm/")
	r.waitFor(t, "waiting for the repo key at "+key)
	r.waitFor(t, "gpg --export-secret-keys "+b.fpr+" | ssh x")
	write(t, key, b.secret, 0o600)
	if err := r.wait(t); err != nil {
		t.Fatalf("repo.sh: %v\n%s", err, r.out)
	}
	out = r.out.String()
	t.Log(out)
	for _, w := range []string{
		"versions   1.0.0 1.0.0-beta.2 1.0.0-beta.1",
		"url        https://example.test/vm",
		"v1.0.0-beta.1: SHA256SUMS signed by the release key, packages match",
		"signed; deleted the key " + key,
		"the site in build/pages (",
		"  deb/InRelease", "  rpm/repodata/repomd.xml.asc", "  vmchamp.repo", "  index.html",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q", w)
		}
	}
	gone(t, key)
	gone(t, filepath.Join(b.keydir, "gnupg"))
	gone(t, filepath.Join(b.repo, "build/.pages-work"))
	site := filepath.Join(b.repo, "build/pages")
	pk, _ := os.ReadFile(filepath.Join(site, "deb/Packages"))
	for _, v := range []string{"1.0.0-1", "1.0.0~beta.2-1", "1.0.0~beta.1-1"} {
		if !strings.Contains(string(pk), "\nVersion: "+v+"\n") {
			t.Errorf("Packages lacks %s:\n%s", v, pk)
		}
	}
	if strings.Contains(string(pk), "0.9.0") {
		t.Error("Packages has 0.9.0, the 4th")
	}
	// Checked again here, with the public key alone.
	home := filepath.Join(b.dir, "verify")
	_ = os.MkdirAll(home, 0o700)
	env := gpgHome(t, home)
	runIn(t, site, env, "gpg", "--batch", "--import", "vmchamp.asc")
	runIn(t, site, env, "gpg", "--batch", "--verify", "deb/InRelease")
	runIn(t, site, env, "gpg", "--batch", "--verify", "deb/Release.gpg", "deb/Release")
	runIn(t, site, env, "gpg", "--batch", "--verify", "rpm/repodata/repomd.xml.asc", "rpm/repodata/repomd.xml")
	db := filepath.Join(b.dir, "rpmdb")
	runIn(t, site, nil, "rpmkeys", "--dbpath", db, "--import", "vmchamp.asc")
	if k := runIn(t, site, nil, "rpmkeys", "--dbpath", db, "--checksig", "rpm/vmchamp-1.0.0-1.x86_64.rpm"); !strings.HasSuffix(k, ": digests signatures OK\n") {
		t.Errorf("rpm signature: %s", k)
	}
	for f, want := range map[string]string{
		"vmchamp.repo":    "baseurl=https://example.test/vm/rpm/\nenabled=1\ngpgcheck=1\nrepo_gpgcheck=1\ngpgkey=https://example.test/vm/vmchamp.asc\n",
		"vmchamp.sources": "URIs: https://example.test/vm/deb/\nSuites: ./\nSigned-By: /etc/apt/keyrings/vmchamp.asc\n",
		"index.html":      "sudo curl -fsSLo /etc/apt/sources.list.d/vmchamp.sources https://example.test/vm/vmchamp.sources\nsudo apt update &amp;&amp; sudo apt install vmchamp",
	} {
		if b, _ := os.ReadFile(filepath.Join(site, f)); !strings.Contains(string(b), want) {
			t.Errorf("%s lacks %q:\n%s", f, want, b)
		}
	}
	idx, _ := os.ReadFile(filepath.Join(site, "index.html"))
	if !strings.Contains(string(idx), b.fpr[:4]+" "+b.fpr[4:8]) {
		t.Errorf("index.html lacks the fingerprint %s", b.fpr)
	}
}

// What --sign refuses before it waits for the repo key: a release
// signed by another key, signed for another version, a package changed
// after its sums.
func TestRepoBadRelease(t *testing.T) {
	other := releaseKeyOther(t)
	for _, c := range []struct {
		name    string
		key     *minisign.SecretKey
		comment string
		tamper  bool
		want    string
	}{
		{"other key", &other, "", false, "signed with another key"},
		{"other version", nil, "vmchamp 0.9.9", false, `signed for "vmchamp 0.9.9", not "vmchamp 1.0.0"`},
		{"changed package", nil, "", true, "v1.0.0's packages do not match its SHA256SUMS"},
	} {
		t.Run(c.name, func(t *testing.T) {
			b := newRepoBox(t)
			b.release(t, "1.0.0", false, c.key, c.comment)
			b.fetch(t)
			if c.tamper {
				write(t, filepath.Join(b.repo, "build/repo/v1.0.0/vmchamp_1.0.0_amd64.deb"), "changed", 0o644)
			}
			out, err := b.run(t, nil, "--sign", "--key-wait", "1")
			mustFail(t, out, err, c.want)
			if strings.Contains(out, "waiting for the repo key") {
				t.Error("waited for the key")
			}
			gone(t, filepath.Join(b.repo, "build/pages"))
		})
	}
}

// --fetch checks the packages' sums too (a download that does not match).
func TestRepoFetchBadPackage(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", false, nil, "")
	write(t, filepath.Join(b.dir, "github/v1.0.0/vmchamp-1.0.0-1.x86_64.rpm"), "changed", 0o644)
	out, err := b.run(t, nil, "--fetch")
	mustFail(t, out, err, "v1.0.0's packages do not match its SHA256SUMS")
}

// Another key than tools/repo-key.pub.asc's is refused, and deleted
// with its GnuPG home; so is a public key.
func TestRepoWrongKey(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	fpr, pub, sec := gpgKey(t, "someone else")
	for name, c := range map[string]struct{ key, want string }{
		"other": {sec, "is key " + fpr + ", tools/repo-key.pub.asc is " + b.fpr},
		"pub":   {pub, "has no secret key"},
	} {
		t.Run(name, func(t *testing.T) {
			write(t, b.key(), c.key, 0o600)
			out, err := b.run(t, nil, "--sign")
			mustFail(t, out, err, c.want)
			gone(t, b.key())
			gone(t, filepath.Join(b.keydir, "gnupg"))
			gone(t, filepath.Join(b.repo, "build/pages"))
		})
	}
}

// The preflight: --fetch --dry-run makes nothing; --sign refuses a key
// folder not in RAM, no public key, no fetched releases.
func TestRepoPreflight(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	out, err := b.run(t, nil, "--fetch", "--dry-run")
	if err != nil || !strings.Contains(out, "versions   1.0.0 (build/release) (keep 3)") {
		t.Errorf("--dry-run: %v\n%s", err, out)
	}
	gone(t, filepath.Join(b.repo, "build/repo"))
	out, err = b.run(t, nil, "--sign")
	mustFail(t, out, err, "no releases in build/repo/versions")
	b.fetch(t)

	if disk := t.TempDir(); !onTmpfs(disk) {
		out, err = b.run(t, []string{"VMCHAMP_REPO_KEYDIR=" + disk}, "--sign", "--key-wait", "1")
		mustFail(t, out, err, "not in RAM (tmpfs): the repo key must not touch a disk")
	}
	out, err = b.run(t, []string{"VMCHAMP_REPO_KEYDIR=" + filepath.Join(b.dir, "none")}, "--sign", "--key-wait", "1")
	mustFail(t, out, err, "no folder "+filepath.Join(b.dir, "none")+" for the repo key")

	_ = os.Remove(filepath.Join(b.repo, "tools/repo-key.pub.asc"))
	out, err = b.run(t, nil, "--sign")
	mustFail(t, out, err, "no tools/repo-key.pub.asc: the repo key's public half")

	out, err = b.run(t, nil, "--fetch", "--keep", "x")
	mustFail(t, out, err, "--keep takes a number")
	out, err = b.run(t, nil)
	mustFail(t, out, err, "--fetch, --sign or --pack?")
}

// --sign outside the signing container names it.
func TestRepoMissingTools(t *testing.T) {
	b := newRepoBox(t)
	bin := filepath.Join(b.dir, "bin2")
	_ = os.MkdirAll(bin, 0o755)
	for _, n := range append(append([]string{}, realTools...), "gpg", "gpgconf", "basename", "find", "tty") {
		if p, err := exec.LookPath(n); err == nil {
			_ = os.Symlink(p, filepath.Join(bin, n))
		}
	}
	out, err := b.run(t, []string{"PATH=" + bin}, "--sign")
	mustFail(t, out, err, "missing: apt-ftparchive createrepo_c rpmsign rpmkeys minisig", "run it in the signing container")
}

// Ctrl+C while it waits deletes what came.
func TestRepoKeyDeletedOnSignal(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	r := b.start(t, nil, "--sign")
	r.waitFor(t, "waiting for the repo key")
	write(t, b.key(), "", 0o600)
	time.Sleep(1200 * time.Millisecond)
	if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := r.wait(t); err == nil {
		t.Fatal("repo.sh went through")
	}
	gone(t, b.key())
	gone(t, filepath.Join(b.repo, "build/.pages-work"))
}
