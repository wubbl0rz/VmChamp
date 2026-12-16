package tools

// The command line release.sh prints for the release signature, run as
// your machine would: SHA256SUMS by name into a fresh temp folder, its
// sha256 checked, signed there, the signature back by name; never
// signed in the folder the workvm can write, never a glob, the temp
// folder gone afterwards. Planted names, a symlink and changed bytes in
// the release folder never get signed.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// userMinisign: minisign on your machine. Logs its folder, the folder's
// names and its arguments to $FAKE_USER_LOG, then signs with the test
// release key (the -s path is ignored: never a real key).
const userMinisign = `#!/bin/sh
{ echo "pwd $(pwd)"; echo "ls $(ls -A | tr '\n' ' ')"; echo "args $*"; } >>"$FAKE_USER_LOG"
m= t=
while [ $# -gt 0 ]; do
	case $1 in -m) m=$2; shift ;; -t) t=$2; shift ;; esac
	shift
done
exec "$FAKE_MINISIG" sign -s "$FAKE_USER_KEY" -m "$m" -t "$t"
`

// userScp: scp, workvm.test:path is path here; logs its arguments.
const userScp = `#!/bin/sh
echo "scp $*" >>"$FAKE_USER_LOG"
n=$#
for a; do
	set -- "$@" "${a#workvm.test:}"
done
shift $n
exec cp "$@"
`

// userShasum: macOS's shasum -a 256 (no sha256sum there).
const userShasum = `#!/bin/sh
[ "$1 $2" = "-a 256" ] || exit 2
shift 2
exec "$REAL_SHA256SUM" "$@"
`

type userBox struct {
	bin, tmp, log, key string
}

// newUser: your machine: its own PATH (fake scp, minisign; sha256sum
// or, mac, shasum), its own TMPDIR.
func newUser(t *testing.T, s *sandbox, mac bool) *userBox {
	t.Helper()
	d := filepath.Join(filepath.Dir(s.repo), "user")
	u := &userBox{bin: filepath.Join(d, "bin"), tmp: filepath.Join(d, "tmp"), log: filepath.Join(d, "log"), key: filepath.Join(d, "minisign2.key")}
	for _, p := range []string{u.bin, u.tmp} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, n := range []string{"sh", "mktemp", "rm", "cut", "cp", "ls", "tr"} {
		p, err := exec.LookPath(n)
		if err != nil {
			t.Skipf("no %s here", n)
		}
		if err := os.Symlink(p, filepath.Join(u.bin, n)); err != nil {
			t.Fatal(err)
		}
	}
	real, err := exec.LookPath("sha256sum")
	if err != nil {
		t.Skip("no sha256sum here")
	}
	if mac {
		write(t, filepath.Join(u.bin, "shasum"), userShasum, 0o755)
	} else if err := os.Symlink(real, filepath.Join(u.bin, "sha256sum")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(u.bin, "scp"), userScp, 0o755)
	write(t, filepath.Join(u.bin, "minisign"), userMinisign, 0o755)
	sk, err := s.key.key.SecretFile()
	if err != nil {
		t.Fatal(err)
	}
	write(t, u.key, string(sk), 0o600)
	return u
}

// run runs the block with sh in a folder of your own.
func (u *userBox) run(t *testing.T, s *sandbox, line string) (string, error) {
	t.Helper()
	return u.runIn(t, s, "sh", line)
}

// runIn runs the block with the shell sh (sh, bash, zsh: pasted there).
func (u *userBox) runIn(t *testing.T, s *sandbox, sh, line string) (string, error) {
	t.Helper()
	cmd := exec.Command(mustLook(t, sh), "-c", line)
	cmd.Dir = filepath.Dir(u.bin)
	cmd.Env = []string{
		"PATH=" + u.bin, "HOME=" + filepath.Dir(u.bin), "TMPDIR=" + u.tmp, "LC_ALL=C",
		"FAKE_USER_LOG=" + u.log, "FAKE_USER_KEY=" + u.key, "FAKE_MINISIG=" + s.key.minisig,
		"REAL_SHA256SUM=" + mustLook(t, "sha256sum"),
	}
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustLook(t *testing.T, n string) string {
	t.Helper()
	p, err := exec.LookPath(n)
	if err != nil {
		t.Skipf("no %s here", n)
	}
	return p
}

func (u *userBox) logged() string {
	b, _ := os.ReadFile(u.log)
	return string(b)
}

// tmpEmpty: the temp folder removed, whatever happened.
func (u *userBox) tmpEmpty(t *testing.T) {
	t.Helper()
	if e, _ := os.ReadDir(u.tmp); len(e) != 0 {
		t.Errorf("the temp folder is left: %v", e)
	}
}

// sigLine: the block for your machine; the folder the host shares
// (vmchamp-info) changes nothing.
func sigLine(t *testing.T, out string) string {
	t.Helper()
	l := pasteBlock(t, out, "\nsign SHA256SUMS on your machine")
	for _, bad := range []string{"*", "scp -r", "-m build/", "-m \"$d", "minisign -S -s ~/.minisign/minisign2.key -m " + "build", "&&"} {
		if strings.Contains(l, bad) {
			t.Errorf("the block has %q:\n%s", bad, l)
		}
	}
	for _, want := range []string{
		"\n  d=$(mktemp -d); trap 'rm -rf \"$d\"' EXIT; cd \"$d\"\n",
		"\n  scp -- 'workvm.test:", "/build/release/v9.9.9/SHA256SUMS' ./SHA256SUMS\n",
		"\n  [ -f SHA256SUMS ]\n  [ ! -L SHA256SUMS ]\n",
		"\n  h=$( (sha256sum -- SHA256SUMS 2>/dev/null || shasum -a 256 -- SHA256SUMS) | cut -c1-64)\n",
		"\n  minisign -S -s ~/.minisign/minisign2.key -m SHA256SUMS -t \"vmchamp 9.9.9\"\n",
		"\n  scp -- SHA256SUMS.minisig2 'workvm.test:",
	} {
		if !strings.Contains(l, want) {
			t.Errorf("the block lacks %q:\n%s", want, l)
		}
	}
	return l
}

func shared(t *testing.T, s *sandbox) {
	write(t, filepath.Join(s.bin, "vmchamp-info"), "#!/bin/sh\ncat <<'EOF'\n  \"mounts\": [\n    {\n      \"guest\": \""+filepath.Dir(s.repo)+"\"\n    }\n  ],\nEOF\n", 0o755)
}

// The line as printed signs a copy in a temp folder and the release
// takes it; with sha256sum and with macOS's shasum.
func TestReleaseSignLineSigns(t *testing.T) {
	for _, c := range []struct {
		name, sh string
		mac      bool
	}{{"linux", "sh", false}, {"mac", "sh", true}, {"bash", "bash", false}, {"zsh", "zsh", true}} {
		mac := c.mac
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t)
			shared(t, s)
			u := newUser(t, s, mac)
			r := s.start(t, nil, "--yes", "--no-repo", "--sig-wait", "60", "v9.9.9")
			r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2 (at most 60 s")
			line := sigLine(t, r.out.String())
			if out, err := u.runIn(t, s, c.sh, line); err != nil {
				t.Fatalf("the line: %v\n%s\n%s", err, out, u.logged())
			}
			if err := r.wait(t); err != nil {
				t.Fatalf("release.sh: %v\n%s", err, r.out)
			}
			log := u.logged()
			rel := filepath.Join(s.repo, "build/release/v9.9.9")
			if !strings.Contains(log, "pwd "+u.tmp+"/") || strings.Contains(log, "pwd "+rel) {
				t.Errorf("minisign not in a temp folder:\n%s", log)
			}
			if !strings.Contains(log, "ls SHA256SUMS \n") || !strings.Contains(log, "args -S -s "+filepath.Dir(u.bin)+"/.minisign/minisign2.key -m SHA256SUMS -t vmchamp 9.9.9\n") {
				t.Errorf("minisign's folder or arguments:\n%s", log)
			}
			if !strings.Contains(r.out.String(), `trusted comment "vmchamp 9.9.9"`) {
				t.Errorf("not taken:\n%s", r.out)
			}
			u.tmpEmpty(t)
		})
	}
}

// Planted in the release folder (the workvm writes it): other names
// never travel or get signed; a SHA256SUMS that is a symlink to a file
// of yours, or other bytes, is never signed and the temp folder goes.
func TestReleaseSignLinePlanted(t *testing.T) {
	for _, c := range []struct {
		name  string
		plant func(t *testing.T, rel, secret string)
		ok    bool
	}{
		{"names", func(t *testing.T, rel, _ string) {
			for _, n := range []string{"-s", "--help", "*", "SHA256SUMS.minisig2.x", "a b", "$(touch pwned)"} {
				write(t, filepath.Join(rel, n), "planted\n", 0o644)
			}
		}, true},
		{"symlink", func(t *testing.T, rel, secret string) {
			b, _ := os.ReadFile(filepath.Join(rel, "SHA256SUMS"))
			write(t, secret, string(b)+"x\n", 0o600)
			if err := os.Remove(filepath.Join(rel, "SHA256SUMS")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(secret, filepath.Join(rel, "SHA256SUMS")); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"bytes", func(t *testing.T, rel, _ string) {
			write(t, filepath.Join(rel, "SHA256SUMS"), "0000  evil\n", 0o644)
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSandbox(t)
			u := newUser(t, s, false)
			r := s.start(t, nil, "--yes", "--no-repo", "--sig-wait", "60", "v9.9.9")
			r.waitFor(t, "waiting for build/release/v9.9.9/SHA256SUMS.minisig2 (at most 60 s")
			line := sigLine(t, r.out.String())
			rel := filepath.Join(s.repo, "build/release/v9.9.9")
			secret := filepath.Join(filepath.Dir(u.bin), "secret")
			c.plant(t, rel, secret)
			out, err := u.run(t, s, line)
			log := u.logged()
			u.tmpEmpty(t)
			gone(t, filepath.Join(filepath.Dir(u.bin), "pwned"))
			gone(t, secret+".minisig2")
			if !c.ok {
				if err == nil || strings.Contains(log, "args ") {
					t.Fatalf("signed: %v\n%s\n%s", err, out, log)
				}
				if !strings.Contains(out, "SHA256SUMS is not the one release.sh built: not signed") {
					t.Errorf("no reason: %s", out)
				}
				gone(t, filepath.Join(rel, "SHA256SUMS.minisig2"))
				return
			}
			if err != nil {
				t.Fatalf("the line: %v\n%s\n%s", err, out, log)
			}
			if !strings.Contains(log, "ls SHA256SUMS \n") || strings.Count(log, "scp ") != 2 {
				t.Errorf("more than SHA256SUMS travelled:\n%s", log)
			}
			if err := r.wait(t); err != nil {
				t.Fatalf("release.sh: %v\n%s", err, r.out)
			}
		})
	}
}
