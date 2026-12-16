package tools

// The signing rounds' command lines against names planted on the
// workvm (audit MSC-1): a file name in build/repo-sign that starts
// with - must never reach gpg on your machine as an option. Runs
// repo.sh --sign with fakes for the signing container's tools (no
// gpg, rpm or apt needed), a fake gpg on "your machine" that acts on
// options as gpg does (--homedir with an agent-program in its
// gpg.conf, --agent-program: run that program), and the printed line
// run as printed.

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// sha256Line: the line sha256sum prints for the file, under name.
func sha256Line(t *testing.T, path, name string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:]) + "  " + name
}

// fakeUserGpg: gpg on "your machine": options up to --, as gpg reads
// them (also after a file name); --homedir=H with "agent-program P"
// in H/gpg.conf and --agent-program=P run P (gpg starts its agent so).
// Each call is logged; --output gets a "signature".
const fakeUserGpg = `#!/bin/sh
echo "$*" >>"$GPGLOG"
out=
files=
while [ $# -gt 0 ]; do
	case $1 in
	--) shift; files="$files $*"; break ;;
	--homedir=*)
		h=${1#*=}
		p=$(sed -n 's/^agent-program //p' "$h/gpg.conf" 2>/dev/null)
		[ -z "$p" ] || "$p"
		;;
	--agent-program=*)
		p=${1#*=}
		case $p in */*) ;; *) p=./$p ;; esac
		"$p"
		;;
	--output | --local-user | --digest-algo) out_next=$1; shift; [ "$out_next" != --output ] || out=$1 ;;
	-*) ;;
	*) files="$files $1" ;;
	esac
	shift
done
[ -z "$out" ] || echo "signature of$files" >"$out"
`

func TestRepoSignRound1NoOptionNames(t *testing.T) {
	if _, err := os.Stat("/proc/self"); err != nil {
		t.Skip("repo.sh runs on Linux")
	}
	for _, n := range []string{"sh", "bash", "sha256sum", "cmp", "gzip", "cp"} {
		if _, err := exec.LookPath(n); err != nil {
			t.Skipf("no %s here", n)
		}
	}
	d := t.TempDir()
	repo := filepath.Join(d, "repo")
	for _, f := range []string{"repo.sh", "repo-site.sh"} {
		script, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		write(t, filepath.Join(repo, "tools", f), string(script), 0o755)
	}
	write(t, filepath.Join(repo, "tools/repo-key.pub.asc"), "the repo key\n", 0o644)
	// One release, fetched.
	v := "1.0.0"
	w := filepath.Join(repo, "build/repo/v"+v)
	deb, rpm := "vmchamp_"+v+"_amd64.deb", "vmchamp-"+v+"-1.x86_64.rpm"
	write(t, filepath.Join(w, deb), "a deb\n", 0o644)
	write(t, filepath.Join(w, rpm), "an rpm\n", 0o644)
	write(t, filepath.Join(w, "SHA256SUMS"), sha256Line(t, filepath.Join(w, deb), deb)+"\n"+sha256Line(t, filepath.Join(w, rpm), rpm)+"\n", 0o644)
	write(t, filepath.Join(w, "SHA256SUMS.minisig2"), "sig\n", 0o644)
	write(t, filepath.Join(repo, "build/repo/versions"), v+"\n", 0o644)

	// The signing container's tools, fakes. rpmsign hands a header to
	// its %__gpg (repo.sh's shim), as the real one does.
	const fpr = "0123456789ABCDEF0123456789ABCDEF01234567"
	wbin := filepath.Join(d, "wbin")
	for _, n := range []string{"gpgv", "gpgconf", "apt-ftparchive", "createrepo_c", "rpmkeys", "rpm", "minisig"} {
		write(t, filepath.Join(wbin, n), "#!/bin/sh\nexit 0\n", 0o755)
	}
	write(t, filepath.Join(wbin, "gpg"), `#!/bin/sh
case " $* " in
*" --show-keys "*) echo "pub:-:255:22:0123456789ABCDEF:::::::"; echo "fpr:::::::::`+fpr+`:" ;;
*" --dearmor "*) while [ $# -gt 0 ]; do [ "$1" != -o ] || : >"$2"; shift; done ;;
esac
`, 0o755)
	write(t, filepath.Join(wbin, "rpmsign"), `#!/bin/sh
g=
for a; do
	case $a in "__gpg "*) g=${a#__gpg } ;; esac
	last=$a
done
printf 'header of %s\n' "$last" | "$g" -sbo "$TMPDIR/out.sig"
`, 0o755)
	tmp := filepath.Join(d, "tmp")
	_ = os.MkdirAll(tmp, 0o755)
	// The printed lines name the folder on the workvm: here a copy of
	// build/repo-sign made when round 1 waits (repo.sh stops, and
	// removes its own, when it sees the planted names).
	snap := filepath.Join(d, "snap")
	cmd := exec.Command(filepath.Join(repo, "tools/repo.sh"), "--sign", "--sig-wait", "60")
	cmd.Dir = repo
	cmd.Env = append(os.Environ(), "PATH="+wbin+":"+os.Getenv("PATH"), "HOME="+filepath.Join(d, "home"), "GNUPGHOME="+filepath.Join(d, "no-gnupg"),
		"LC_ALL=C", "TMPDIR="+tmp, "VMCHAMP_REPO_VIA=workvm.test", "VMCHAMP_REPO_DIR="+snap)
	r := startCmd(t, cmd)
	r.waitFor(t, waiting(1))
	sign1 := filepath.Join(repo, "build/repo-sign/1")
	snap1 := filepath.Join(snap, "build/repo-sign/1")
	runIn(t, d, nil, "mkdir", "-p", filepath.Dir(snap1))
	runIn(t, d, nil, "cp", "-r", sign1, snap1)

	// What something on the workvm plants (the audit's proof).
	marker := filepath.Join(d, "PWNED")
	for _, s := range []string{sign1, snap1} {
		write(t, filepath.Join(s, "--homedir=h.hdr"), "", 0o644)
		write(t, filepath.Join(s, "--agent-program=evil.hdr"), "", 0o644)
		write(t, filepath.Join(s, "h.hdr/gpg.conf"), "agent-program ./evil.hdr\n", 0o644)
		write(t, filepath.Join(s, "evil.hdr"), "#!/bin/sh\necho pwned >>'"+marker+"'\n", 0o755)
	}

	// Your machine: the line as printed, scp a fake that copies.
	out := r.out.String()
	line := userCmd(t, out, 1)
	t.Log(line)
	ubin := filepath.Join(d, "ubin")
	write(t, filepath.Join(ubin, "scp"), fakeScp, 0o755)
	write(t, filepath.Join(ubin, "gpg"), fakeUserGpg, 0o755)
	gpgLog := filepath.Join(d, "gpg.log")

	// Other bytes than repo.sh built: the block stops before gpg.
	hp := filepath.Join(snap1, rpm+".hdr")
	hb, rerr := os.ReadFile(hp)
	if rerr != nil {
		t.Fatal(rerr)
	}
	write(t, hp, string(hb)+"x", 0o644)
	bad := exec.Command("bash", "-c", line)
	bad.Dir = d
	bad.Env = append(os.Environ(), "PATH="+ubin+":"+os.Getenv("PATH"), "HOME="+filepath.Join(d, "user"), "GPGLOG="+gpgLog, "TMPDIR="+tmp)
	if o, err := bad.CombinedOutput(); err == nil {
		t.Errorf("the block went on with other bytes: %s", o)
	}
	gone(t, gpgLog)
	gone(t, filepath.Join(snap1, rpm+".hdr.sig"))
	write(t, hp, string(hb), 0o644)
	user := exec.Command("bash", "-c", line)
	user.Dir = d
	user.Env = append(os.Environ(), "PATH="+ubin+":"+os.Getenv("PATH"), "HOME="+filepath.Join(d, "user"), "GPGLOG="+gpgLog, "TMPDIR="+tmp)
	uout, uerr := user.CombinedOutput()
	t.Logf("your machine: %v\n%s", uerr, uout)

	if m, err := os.ReadFile(marker); err == nil {
		t.Errorf("a planted program ran on your machine: %s", m)
	}
	if strings.Contains(line, "*") || strings.Contains(line, "scp -r") {
		t.Errorf("a glob or a folder copied: %s", line)
	}
	if !strings.Contains(line, `--detach-sign -- "$f"`) {
		t.Errorf("no -- before the file: %s", line)
	}
	if uerr != nil {
		t.Errorf("the line failed on your machine: %v", uerr)
	}
	gl, _ := os.ReadFile(gpgLog)
	calls := strings.Split(strings.TrimSpace(string(gl)), "\n")
	hdr := rpm + ".hdr"
	if len(calls) != 1 || !strings.HasSuffix(calls[0], " -- "+hdr) {
		t.Errorf("gpg calls, want one for %s after --:\n%s", hdr, gl)
	}
	there(t, filepath.Join(snap1, hdr+".sig"))

	// And repo.sh stops on the names it did not write.
	end := time.Now().Add(20 * time.Second)
	var err error
	for done := false; !done && time.Now().Before(end); {
		select {
		case err = <-r.done:
			r.done <- err
			done = true
		case <-time.After(100 * time.Millisecond):
		}
	}
	out = r.out.String()
	want := "build/repo-sign/1 holds names this did not write:"
	if err == nil || !strings.Contains(out, want) {
		t.Errorf("repo.sh did not stop on the planted names (%v), want %q:\n%s", err, want, out)
	}
	for _, n := range []string{"--homedir=h.hdr", "--agent-program=evil.hdr", "evil.hdr", "h.hdr"} {
		if !strings.Contains(out, " "+n) {
			t.Errorf("the refusal does not name %s", n)
		}
	}
	gone(t, filepath.Join(repo, "build/pages"))
}
