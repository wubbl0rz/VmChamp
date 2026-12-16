package tools

// Tests of tools/repo.sh with the real tools (gpg, gpgv, apt-ftparchive,
// createrepo_c, rpmsign, nfpm; skipped where one is missing), a
// throwaway repo key and a throwaway release key (signatures made in
// Go; minisig built with that key compiled in, as the repotools image
// has one built with the real key), in a temp git repo. The repo key
// lives only in "your machine": a home of its own (user/) where the
// fake signer runs the command lines repo.sh prints, as printed (scp a
// fake that copies). No gpg here uses ~/.gnupg: each has its own
// GNUPGHOME in a temp dir.

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/minisign"
)

// repoTools are what a full repo.sh run needs.
var repoTools = []string{"gpg", "gpgv", "gpgconf", "apt-ftparchive", "createrepo_c", "rpmsign", "rpmkeys", "nfpm", "curl", "git", "cmp"}

type repoBox struct {
	dir, repo string
	rel       testReleaseKey
	fpr       string
	// user: the home of "your machine", the repo key in
	// user/.vmchamp-repo-gnupg; userBin: its PATH's fakes (scp).
	user, userBin string
	env           []string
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

// gpgKeyIn makes an Ed25519 signing key with the password pass ("":
// none) in the GnuPG home and returns its fingerprint and public key.
func gpgKeyIn(t *testing.T, home, name, pass string) (fpr, pub string) {
	t.Helper()
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	env := gpgHome(t, home)
	runIn(t, home, env, "gpg", "--batch", "--quiet", "--pinentry-mode", "loopback", "--passphrase", pass, "--quick-gen-key", name, "ed25519", "sign", "never")
	for _, l := range strings.Split(runIn(t, home, env, "gpg", "--batch", "--with-colons", "--list-keys"), "\n") {
		if f := strings.Split(l, ":"); f[0] == "fpr" && fpr == "" {
			fpr = f[9]
		}
	}
	return fpr, runIn(t, home, env, "gpg", "--batch", "--armor", "--export", fpr)
}

// gpgKey makes a key as gpgKeyIn in a home of its own; it returns the
// home too.
func gpgKey(t *testing.T, name string) (fpr, pub, home string) {
	t.Helper()
	home, err := os.MkdirTemp("", "gpg")
	if err != nil {
		t.Fatal(err)
	}
	fpr, pub = gpgKeyIn(t, home, name, "")
	return fpr, pub, home
}

// pinentry: a pinentry for gpg-agent (pinentry-program) that answers
// pass; with log, one that writes a line there and refuses.
func pinentry(pass, log string) string {
	pin := "echo 'D " + pass + "'; echo OK"
	head := ""
	if log != "" {
		head = "echo 'pinentry called' >>'" + log + "'\n"
		pin = "echo 'ERR 83886179 Operation cancelled'"
	}
	return "#!/bin/sh\n" + head + "echo OK\nwhile read -r c _; do\n\tcase $c in\n\tGETPIN) " + pin + " ;;\n\tBYE) echo OK; exit 0 ;;\n\t*) echo OK ;;\n\tesac\ndone\n"
}

// userPass: the repo key's password on "your machine".
const userPass = "the-repo-key-password"

// fakeScp copies: host:path is path (scp [--] src... dst).
const fakeScp = `#!/bin/sh
n=$#
for a; do
	set -- "$@" "${a#workvm.test:}"
done
shift $n
exec cp "$@"
`

func newRepoBox(t *testing.T) *repoBox {
	t.Helper()
	if _, err := os.Stat("/proc/self"); err != nil {
		t.Skip("repo.sh runs on Linux")
	}
	needRepoTools(t)
	d := t.TempDir()
	b := &repoBox{dir: d, repo: filepath.Join(d, "repo"), rel: releaseKey(t), user: filepath.Join(d, "user"), userBin: filepath.Join(d, "userbin")}
	// minisig on PATH, as in the repotools image.
	bin := filepath.Join(d, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b.rel.minisig, filepath.Join(bin, "minisig")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(b.userBin, "scp"), fakeScp, 0o755)
	b.env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "HOME="+filepath.Join(d, "home"), "LC_ALL=C",
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t",
		"VMCHAMP_RELEASES=file://"+filepath.Join(d, "github"), "GNUPGHOME="+filepath.Join(d, "no-gnupg"),
		"VMCHAMP_REPO_VIA=workvm.test", "VMCHAMP_REPO_DIR="+filepath.Join(d, "repo"))
	// The repo key on "your machine", under a password its pinentry
	// gives (gpg-agent asks it, as yours does).
	ukey := filepath.Join(b.user, ".vmchamp-repo-gnupg")
	if err := os.MkdirAll(ukey, 0o700); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(d, "user-pinentry"), pinentry(userPass, ""), 0o755)
	write(t, filepath.Join(ukey, "gpg-agent.conf"), "pinentry-program "+filepath.Join(d, "user-pinentry")+"\n", 0o600)
	var pubKey string
	b.fpr, pubKey = gpgKeyIn(t, ukey, "vmchamp repo test key", userPass)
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

// waiting: repo.sh's line when it waits for round n.
func waiting(n int) string {
	return "waiting for the signatures in build/repo-sign/" + string(rune('0'+n))
}

// userCmd: round n's command line for your machine in repo.sh's
// output.
func userCmd(t *testing.T, out string, n int) string {
	t.Helper()
	end := strings.Index(out, waiting(n))
	if end < 0 {
		t.Fatalf("no round %d in:\n%s", n, out)
	}
	start := strings.LastIndex(out[:end], "\nsign ")
	if start < 0 {
		t.Fatalf("no round %d in:\n%s", n, out)
	}
	return pasteBlock(t, out[start:end], "\nsign ")
}

// userEnv: your machine's environment: HOME with the repo key, scp a
// fake, no GNUPGHOME.
func (b *repoBox) userEnv() []string {
	var env []string
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "GNUPGHOME=") && !strings.HasPrefix(e, "HOME=") && !strings.HasPrefix(e, "PATH=") {
			env = append(env, e)
		}
	}
	return append(env, "HOME="+b.user, "PATH="+b.userBin+":"+os.Getenv("PATH"))
}

// userRun runs a command line as you would on your machine.
func (b *repoBox) userRun(t *testing.T, line string) {
	t.Helper()
	runIn(t, b.dir, b.userEnv(), "sh", "-c", line)
}

// signRounds plays your machine for a running --sign: each round's
// command line run as printed.
func (b *repoBox) signRounds(t *testing.T, r *started) {
	t.Helper()
	for n := 1; n <= 2; n++ {
		r.waitFor(t, waiting(n))
		b.userRun(t, userCmd(t, r.out.String(), n))
	}
}

// signSite: --sign with args, both rounds signed on "your machine";
// fails the test unless it went through.
func (b *repoBox) signSite(t *testing.T, extra []string, args ...string) string {
	t.Helper()
	r := b.start(t, extra, append([]string{"--sign"}, args...)...)
	b.signRounds(t, r)
	if err := r.wait(t); err != nil {
		t.Fatalf("repo.sh --sign: %v\n%s", err, r.out)
	}
	return r.out.String()
}

// The site of the newest 3 releases, two of them local and one from
// GitHub, signed on "your machine" by the command lines as printed.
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
	out = b.signSite(t, nil, "--url", "https://example.test/vm/")
	t.Log(out)
	g := "gpg --local-user " + b.fpr + " --digest-algo SHA512"
	at := "'workvm.test:" + b.repo + "/build/repo-sign/"
	for _, w := range []string{
		"versions   1.0.0 1.0.0-beta.2 1.0.0-beta.1",
		"url        https://example.test/vm",
		"key        repo key " + b.fpr + ", signs on your machine",
		"v1.0.0-beta.1: SHA256SUMS signed by the release key, packages match",
		"sign the rpm headers (3) on your machine with the repo key " + b.fpr + " (gpg, asks its password; scp from and to workvm.test, VMCHAMP_RELEASE_VIA):",
		"sign Release and repomd.xml on your machine with the repo key " + b.fpr + " (gpg; asks its password again only when gpg-agent forgot it, by default after 10 min; scp from and to workvm.test, VMCHAMP_RELEASE_VIA):",
		"  vmchamp-1.0.0-beta.1-1.x86_64.rpm.hdr.sig: good",
		"the rpms signed by the repo key",
		"\n\n    ( set -e\n" +
			"      d=$(mktemp -d); trap 'rm -rf \"$d\"' EXIT; cd \"$d\"\n" +
			"      scp -- \\\n        " + at + "2/Release' \\\n        " + at + "2/repomd.xml' \\\n        .\n" +
			"      printf '%s\\n' \\\n" +
			"        '" + sha256Line(t, filepath.Join(b.repo, "build/pages/deb/Release"), "Release") + "' \\\n" +
			"        '" + sha256Line(t, filepath.Join(b.repo, "build/pages/rpm/repodata/repomd.xml"), "repomd.xml") + "' |\n" +
			"        sha256sum -c --quiet --strict -\n" +
			"      export GNUPGHOME=\"$HOME/.vmchamp-repo-gnupg\"\n" +
			"      " + g + " \\\n        --clearsign --output InRelease -- Release\n" +
			"      " + g + " \\\n        --armor --output repomd.xml.asc --detach-sign -- repomd.xml\n" +
			"      scp -- 'InRelease' 'repomd.xml.asc' \\\n        " + at + "2/'\n    )\n\n",
		"  InRelease: good", "  repomd.xml.asc: good",
		"the site in build/pages (",
		"  deb/InRelease", "  rpm/repodata/repomd.xml.asc", "  vmchamp.asc",
	} {
		if !strings.Contains(out, w) {
			t.Errorf("output lacks %q", w)
		}
	}
	// Round 1: the three headers by name (sorted), each sum, each after --.
	hdrs := []string{"vmchamp-1.0.0-1.x86_64.rpm.hdr", "vmchamp-1.0.0-beta.1-1.x86_64.rpm.hdr", "vmchamp-1.0.0-beta.2-1.x86_64.rpm.hdr"}
	var from, sums, hnames, sigs string
	for i, h := range hdrs {
		send := " \\\n"
		if i == len(hdrs)-1 {
			send = " |\n"
		}
		from += "        " + regexp.QuoteMeta(at+"1/"+h+"'") + regexp.QuoteMeta(" \\\n")
		sums += "        '[0-9a-f]{64}  " + regexp.QuoteMeta(h) + "'" + regexp.QuoteMeta(send)
		hnames += regexp.QuoteMeta(" \\\n  '" + h + "'")
		sigs += " '" + h + ".sig'"
	}
	r1 := regexp.MustCompile(regexp.QuoteMeta("\n    ( set -e\n      d=$(mktemp -d); trap 'rm -rf \"$d\"' EXIT; cd \"$d\"\n      scp -- \\\n") +
		from + regexp.QuoteMeta("        .\n      printf '%s\\n' \\\n") + sums +
		regexp.QuoteMeta("        sha256sum -c --quiet --strict -\n      export GNUPGHOME=\"$HOME/.vmchamp-repo-gnupg\"\n      for f in") +
		strings.ReplaceAll(hnames, "\\\n  '", "\\\n        '") +
		regexp.QuoteMeta("\n      do\n        "+g+" \\\n          --no-armor --output \"$f.sig\" --detach-sign -- \"$f\"\n      done\n      scp --"+sigs+" \\\n        "+at+"1/'\n    )\n"))
	if !r1.MatchString(out) {
		t.Errorf("no round 1 block as %s", r1)
	}
	if strings.Contains(out, "in the project folder") || strings.Contains(out, "scp -r") {
		t.Error("a command for the project folder or a folder copied")
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "    ") && strings.Contains(l, "*") {
			t.Errorf("a glob in %s", l)
		}
	}
	gone(t, filepath.Join(b.repo, "build/repo-sign"))
	gone(t, filepath.Join(b.repo, "build/.pages-work"))
	site := filepath.Join(b.repo, "build/pages")
	gone(t, filepath.Join(site, "deb/Release.gpg"))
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
	runIn(t, site, env, "gpg", "--batch", "--verify", "rpm/repodata/repomd.xml.asc", "rpm/repodata/repomd.xml")
	db := filepath.Join(b.dir, "rpmdb")
	runIn(t, site, nil, "rpmkeys", "--dbpath", db, "--import", "vmchamp.asc")
	for _, v := range []string{"1.0.0", "1.0.0-beta.2", "1.0.0-beta.1"} {
		if k := runIn(t, site, nil, "rpmkeys", "--dbpath", db, "--checksig", "rpm/vmchamp-"+v+"-1.x86_64.rpm"); !strings.HasSuffix(k, ": digests signatures OK\n") {
			t.Errorf("rpm signature: %s", k)
		}
	}
	// deb/, rpm/ and the key: nothing else.
	top, err := os.ReadDir(site)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range top {
		names = append(names, e.Name())
	}
	if got := strings.Join(names, " "); got != "deb rpm vmchamp.asc" {
		t.Errorf("the site holds %s, want deb rpm vmchamp.asc", got)
	}
}

// The repo key never is on this side: repo.sh runs with your machine's
// GnuPG homes in reach (GNUPGHOME, ~/.gnupg, ~/.vmchamp-repo-gnupg: a
// copy of the key, its password asked by a pinentry that only logs and
// refuses), so any use of that secret key here would call it. And
// every gpg here (a wrapper logs them) only reads public keys.
func TestRepoNoSecretHere(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	trip := filepath.Join(b.dir, "pinentry.log")
	pin := filepath.Join(b.dir, "tripwire-pinentry")
	write(t, pin, pinentry("", trip), 0o755)
	home := filepath.Join(b.dir, "workvm-home")
	src := filepath.Join(b.user, ".vmchamp-repo-gnupg")
	var homes []string
	for _, h := range []string{".gnupg", ".vmchamp-repo-gnupg", "gnupg-env"} {
		dst := filepath.Join(home, h)
		_ = os.MkdirAll(home, 0o755)
		runIn(t, b.dir, nil, "cp", "-r", src, dst)
		for _, f := range []string{"S.gpg-agent", "S.gpg-agent.browser", "S.gpg-agent.extra", "S.gpg-agent.ssh", "S.keyboxd"} {
			_ = os.Remove(filepath.Join(dst, f))
		}
		write(t, filepath.Join(dst, "gpg-agent.conf"), "pinentry-program "+pin+"\n", 0o600)
		gpgHome(t, dst)
		homes = append(homes, dst)
	}
	wrap := filepath.Join(b.dir, "wrap")
	log := filepath.Join(b.dir, "gpg.log")
	for _, n := range []string{"gpg", "gpgv", "gpgconf", "gpg-agent"} {
		p, err := exec.LookPath(n)
		if err != nil {
			continue
		}
		write(t, filepath.Join(wrap, n), "#!/bin/sh\necho \""+n+" GNUPGHOME=${GNUPGHOME:-} $*\" >>"+log+"\nexec "+p+" \"$@\"\n", 0o755)
	}
	out := b.signSite(t, []string{"HOME=" + home, "GNUPGHOME=" + homes[2], "PATH=" + wrap + ":" + filepath.Join(b.dir, "bin") + ":" + os.Getenv("PATH")})
	if _, err := os.Stat(trip); err == nil {
		l, _ := os.ReadFile(trip)
		t.Errorf("the secret key was used on the workvm's side (pinentry asked):\n%s\n%s", l, out)
	}
	l, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range strings.Split(strings.TrimSpace(string(l)), "\n") {
		f := strings.Fields(c)
		ok := false
		switch f[0] {
		case "gpgv":
			ok = strings.Contains(c, " --keyring ") || strings.HasSuffix(c, " --version")
		case "gpgconf":
			ok = strings.Contains(c, " --kill all") || strings.Contains(c, " --remove-socketdir")
		case "gpg":
			for _, a := range []string{" --version", " --show-keys ", " --dearmor "} {
				ok = ok || strings.Contains(c+" ", a)
			}
		}
		for _, h := range homes {
			if strings.Contains(c, "GNUPGHOME="+h+" ") && !strings.HasSuffix(c, " --version") {
				ok = false
			}
		}
		if !ok {
			t.Errorf("a gpg call that may read a secret key here: %s", c)
		}
	}
}

// What --sign refuses before it asks for signatures: a release signed
// by another key, signed for another version, a package changed after
// its sums.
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
			out, err := b.run(t, nil, "--sign", "--sig-wait", "1")
			mustFail(t, out, err, c.want)
			if strings.Contains(out, "waiting for the signatures") {
				t.Error("asked for signatures")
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

// Bad signatures from "your machine" are moved aside and it waits on:
// another key's, an armored rpm header signature, an InRelease of
// another text, SHA-1; then the good ones go through.
func TestRepoBadSignatures(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	_, _, other := gpgKey(t, "someone else")
	oenv := gpgHome(t, other)
	uenv := append(b.userEnv(), "GNUPGHOME="+filepath.Join(b.user, ".vmchamp-repo-gnupg"))
	r := b.start(t, nil, "--sign")
	r.waitFor(t, waiting(1))
	s1 := filepath.Join(b.repo, "build/repo-sign/1")
	hdr := filepath.Join(s1, "vmchamp-1.0.0-1.x86_64.rpm.hdr")
	runIn(t, s1, oenv, "gpg", "--batch", "--yes", "--no-armor", "--output", hdr+".sig", "--detach-sign", hdr)
	r.waitFor(t, "build/repo-sign/1/vmchamp-1.0.0-1.x86_64.rpm.hdr.sig: not the repo key's signature of vmchamp-1.0.0-1.x86_64.rpm.hdr; moved to vmchamp-1.0.0-1.x86_64.rpm.hdr.sig.bad1, waiting on")
	runIn(t, s1, uenv, "gpg", "--batch", "--yes", "--armor", "--output", hdr+".sig", "--detach-sign", hdr)
	r.waitFor(t, "armored, rpm takes a binary signature (gpg --no-armor); moved to vmchamp-1.0.0-1.x86_64.rpm.hdr.sig.bad2")
	b.userRun(t, userCmd(t, r.out.String(), 1))
	r.waitFor(t, waiting(2))
	s2 := filepath.Join(b.repo, "build/repo-sign/2")
	write(t, filepath.Join(b.dir, "Release"), "Origin: someone\n", 0o644)
	runIn(t, s2, uenv, "gpg", "--batch", "--yes", "--clearsign", "--output", filepath.Join(s2, "InRelease"), filepath.Join(b.dir, "Release"))
	r.waitFor(t, "InRelease: its text is not this Release (an old one?); moved to InRelease.bad3")
	rel, err := os.ReadFile(filepath.Join(s2, "Release"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(s2, "InRelease"), clearsignTail(t, b.dir, uenv, string(rel), 2), 0o644)
	r.waitFor(t, "InRelease: its text is not this Release (an old one?); moved to InRelease.bad4")
	runIn(t, s2, uenv, "gpg", "--batch", "--yes", "--digest-algo", "SHA1", "--armor", "--output", "repomd.xml.asc", "--detach-sign", "repomd.xml")
	r.waitFor(t, "repomd.xml.asc: not over SHA-256 or stronger by the key "+b.fpr)
	b.userRun(t, userCmd(t, r.out.String(), 2))
	if err := r.wait(t); err != nil {
		t.Fatalf("repo.sh --sign: %v\n%s", err, r.out)
	}
	there(t, filepath.Join(b.repo, "build/pages/deb/InRelease"))
	gone(t, filepath.Join(b.repo, "build/repo-sign"))
}

// clearsignTail: Release clear signed by the key in env's home, with
// exactly extra empty lines between its text and the signature (GnuPG
// 2.4.9 puts one there, 2.4.7 none); made from Release plus newlines,
// as many as this gpg needs for it.
func clearsignTail(t *testing.T, dir string, env []string, rel string, extra int) string {
	t.Helper()
	want := "\n\n" + rel + strings.Repeat("\n", extra) + "-----BEGIN PGP SIGNATURE-----"
	in, out := filepath.Join(dir, "Release.tail"), filepath.Join(dir, "InRelease.tail")
	for pad := 0; pad <= extra; pad++ {
		write(t, in, rel+strings.Repeat("\n", pad), 0o644)
		runIn(t, dir, env, "gpg", "--batch", "--yes", "--digest-algo", "SHA512", "--clearsign", "--output", out, in)
		s, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(s), want) {
			return string(s)
		}
	}
	t.Fatalf("gpg gives no InRelease with %d empty lines before the signature", extra)
	return ""
}

// GnuPG 2.4.9's InRelease (an empty line before the signature: gpgv
// gives Release and one more "\n") is good, and the site serves it as
// signed.
func TestRepoInReleaseExtraNewline(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	uenv := append(b.userEnv(), "GNUPGHOME="+filepath.Join(b.user, ".vmchamp-repo-gnupg"))
	r := b.start(t, nil, "--sign")
	r.waitFor(t, waiting(1))
	b.userRun(t, userCmd(t, r.out.String(), 1))
	r.waitFor(t, waiting(2))
	s2 := filepath.Join(b.repo, "build/repo-sign/2")
	rel, err := os.ReadFile(filepath.Join(s2, "Release"))
	if err != nil {
		t.Fatal(err)
	}
	in := clearsignTail(t, b.dir, uenv, string(rel), 1)
	write(t, filepath.Join(s2, "InRelease"), in, 0o644)
	r.waitFor(t, "  InRelease: good")
	runIn(t, s2, uenv, "gpg", "--batch", "--yes", "--digest-algo", "SHA512", "--armor", "--output", "repomd.xml.asc", "--detach-sign", "repomd.xml")
	if err := r.wait(t); err != nil {
		t.Fatalf("repo.sh --sign: %v\n%s", err, r.out)
	}
	got, err := os.ReadFile(filepath.Join(b.repo, "build/pages/deb/InRelease"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != in {
		t.Errorf("the site's InRelease is not the one signed:\n%s", got)
	}
}

// No signature in time: it stops, nothing built, nothing left.
func TestRepoSigWait(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	out, err := b.run(t, nil, "--sign", "--sig-wait", "1")
	mustFail(t, out, err, "no good signatures in build/repo-sign/1 after 1 s (build/pages unchanged)")
	gone(t, filepath.Join(b.repo, "build/pages"))
	gone(t, filepath.Join(b.repo, "build/repo-sign"))
	gone(t, filepath.Join(b.repo, "build/.pages-work"))
}

// The preflight: --fetch --dry-run makes nothing; --sign refuses no
// fetched releases, no or an unsafe VMCHAMP_REPO_VIA, no public key.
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

	out, err = b.run(t, []string{"VMCHAMP_REPO_VIA="}, "--sign", "--sig-wait", "1")
	mustFail(t, out, err, "no VMCHAMP_REPO_VIA: the ssh name of this workvm")
	out, err = b.run(t, []string{"VMCHAMP_REPO_VIA=-oProxyCommand=sh", "VMCHAMP_REPO_DIR=/a;id"}, "--sign", "--sig-wait", "1")
	mustFail(t, out, err, `VMCHAMP_REPO_VIA "-oProxyCommand=sh" has characters a shell reads`, `VMCHAMP_REPO_DIR "/a;id" has characters a shell reads`)

	_ = os.Remove(filepath.Join(b.repo, "tools/repo-key.pub.asc"))
	out, err = b.run(t, nil, "--sign")
	mustFail(t, out, err, "no tools/repo-key.pub.asc: the repo key's public half")

	out, err = b.run(t, nil, "--fetch", "--keep", "x")
	mustFail(t, out, err, "--keep takes a number")
	out, err = b.run(t, nil, "--sign", "--sig-wait", "x")
	mustFail(t, out, err, "--sig-wait takes a number")
	out, err = b.run(t, nil)
	mustFail(t, out, err, "--fetch, --sign or --pack?")
}

// --sign outside the signing container names it.
func TestRepoMissingTools(t *testing.T) {
	b := newRepoBox(t)
	bin := filepath.Join(b.dir, "bin2")
	_ = os.MkdirAll(bin, 0o755)
	for _, n := range append(append([]string{}, realTools...), "gpg", "gpgconf", "basename", "find", "cmp") {
		if p, err := exec.LookPath(n); err == nil {
			_ = os.Symlink(p, filepath.Join(bin, n))
		}
	}
	out, err := b.run(t, []string{"PATH=" + bin}, "--sign")
	mustFail(t, out, err, "missing: gpgv apt-ftparchive createrepo_c rpmsign rpmkeys minisig", "run it in the signing container")
}

// Ctrl+C while it waits removes what it made.
func TestRepoSignal(t *testing.T) {
	b := newRepoBox(t)
	b.release(t, "1.0.0", true, nil, "")
	b.fetch(t)
	r := b.start(t, nil, "--sign")
	r.waitFor(t, waiting(1))
	there(t, filepath.Join(b.repo, "build/repo-sign/1/vmchamp-1.0.0-1.x86_64.rpm.hdr"))
	if err := r.cmd.Process.Signal(syscall.SIGINT); err != nil {
		t.Fatal(err)
	}
	if err := r.wait(t); err == nil {
		t.Fatal("repo.sh went through")
	}
	gone(t, filepath.Join(b.repo, "build/repo-sign"))
	gone(t, filepath.Join(b.repo, "build/.pages-work"))
	gone(t, filepath.Join(b.repo, "build/pages"))
}
