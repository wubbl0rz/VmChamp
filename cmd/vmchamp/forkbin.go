package main

// fork offers this binary to a target without vmchamp: sent over ssh to
// ~/.local/bin/vmchamp (where the README installs it) if the target runs the
// same OS and architecture. It never overwrites an existing file there.

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/fork"
	"github.com/wubbl0rz/VmChamp/internal/shq"
	"github.com/wubbl0rz/VmChamp/internal/ui"
	"github.com/wubbl0rz/VmChamp/internal/version"
)

// forkBinShown is the install path on the target, as messages name it.
const forkBinShown = "~/.local/bin/vmchamp"

// forkSSHArgs are ssh's arguments that run remote on host for fork: no
// terminal, and none of the user's ssh config for that host that gets in
// the way of one command on stdin and stdout: a RemoteCommand (a tmux
// session, say) makes ssh refuse the command, a forward can fail on a
// taken port, a LocalCommand runs here.
func forkSSHArgs(host, remote string) []string {
	return []string{"-T", "-o", "ServerAliveInterval=15", "-o", "RemoteCommand=none", "-o", "ClearAllForwardings=yes",
		"-o", "PermitLocalCommand=no", "--", host, remote}
}

// forkRemoteCmd is the command line that runs vmchamp (as --vmchamp names
// it) with args on the target: ~/… there is in the home of the ssh user,
// as the shell would read it unquoted.
func forkRemoteCmd(vmchamp, args string) string {
	if rest, ok := strings.CutPrefix(vmchamp, "~/"); ok {
		return `"$HOME"/` + shq.Quote(rest) + " " + args
	}
	return shq.Quote(vmchamp) + " " + args
}

// forkSSH runs remote on host over ssh; a seam for tests.
var forkSSH = func(ctx context.Context, host, remote string, in io.Reader, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "ssh", forkSSHArgs(host, remote)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
	return cmd.Run()
}

// forkSelf and forkTask are seams for tests.
var forkSelf = os.Executable

var forkTask = func(name string) *ui.Task { return ui.NewTask(name, time.Now()) }

// forkMissingError: the target has no vmchamp (the shell's exit 127).
type forkMissingError struct{ msg string }

func (e *forkMissingError) Error() string { return e.msg }

// errNotInstalled: the user answered no to installing vmchamp on the
// target; fork ends with "nothing forked", like a no to its question.
var errNotInstalled = errors.New("vmchamp not installed on the target")

// forkReach calls send; if the target has no vmchamp and --vmchamp was not
// given, it offers to install this one (forkInstall) and sends again.
func forkReach(ctx context.Context, w io.Writer, host string, o *forkOpts, ask func(q string) (bool, error), send func(vmchamp string) (fork.Reply, error)) (fork.Reply, error) {
	r, err := send(o.vmchamp)
	var miss *forkMissingError
	if err == nil || o.vmchamp != "vmchamp" || !errors.As(err, &miss) {
		return r, err
	}
	path, err := forkInstall(ctx, w, host, o.yes, ask)
	if err != nil {
		return fork.Reply{}, err
	}
	return send(path)
}

// forkUpgrade is the hint for an older vmchamp on host: fork never replaces
// it itself.
func forkUpgrade(host, vmchamp string) string {
	return ui.Cyan(shellWord(vmchamp)+" self upgrade") + " · on " + host
}

type forkTarget struct {
	goos, goarch string // as Go names them
	state        string // of ~/.local/bin/vmchamp: "program", "other" (no program), "none"
	home         string
}

// forkProbeScript prints its answer on a line of its own, apart from whatever
// the shell's startup prints.
const forkProbeScript = `f="$HOME/.local/bin/vmchamp"
if [ -f "$f" ] && [ -x "$f" ]; then s=program
elif [ -e "$f" ] || [ -L "$f" ]; then s=other
else s=none; fi
printf 'vmchamp-probe %s %s %s %s\n' "$(uname -s)" "$(uname -m)" "$s" "$HOME"`

// forkInstallScript writes the binary from stdin ($1 bytes) to a temp file,
// checks its size and that it runs, then links it into place. ln never
// replaces a file, so one that appeared meanwhile wins; a broken transfer
// leaves nothing behind.
const forkInstallScript = `set -e
d="$HOME/.local/bin"; f="$d/vmchamp"
mkdir -p "$d"
if [ -e "$f" ] || [ -L "$f" ]; then echo "vmchamp-install exists"; exit 0; fi
t=$(mktemp "$d/.vmchamp.XXXXXX")
trap 'rm -f "$t"' EXIT
trap 'exit 1' HUP INT TERM PIPE
cat >"$t"
n=$(wc -c <"$t" | tr -d ' ')
if [ "$n" != "$1" ]; then echo "vmchamp-install short $n"; exit 1; fi
chmod 755 "$t"
if ! v=$("$t" --version 2>&1); then echo "vmchamp-install broken $v" | head -n 1; exit 1; fi
if ! ln "$t" "$f" 2>/dev/null; then echo "vmchamp-install exists"; exit 0; fi
echo "vmchamp-install ok $v"
l=$(sh -lc 'command -v vmchamp' </dev/null 2>/dev/null | tail -n 1) || true
echo "vmchamp-install login $l"`

// forkScript runs script with sh whatever the user's login shell is.
func forkScript(script string, args ...string) string {
	s := "sh -c " + shq.Quote(script) + " sh"
	for _, a := range args {
		s += " " + shq.Quote(a)
	}
	return s
}

func forkProbe(ctx context.Context, host string) (*forkTarget, error) {
	var out bytes.Buffer
	err := forkSSH(ctx, host, forkScript(forkProbeScript), nil, &out)
	for _, line := range strings.Split(out.String(), "\n") {
		f := strings.SplitN(strings.TrimPrefix(line, "vmchamp-probe "), " ", 4)
		if !strings.HasPrefix(line, "vmchamp-probe ") || len(f) != 4 {
			continue
		}
		return &forkTarget{goos: goOS(f[0]), goarch: goArch(f[1]), state: f[2], home: f[3]}, nil
	}
	if err == nil {
		err = errors.New("no answer")
	}
	return nil, err
}

func goOS(s string) string {
	return strings.ToLower(s) // Linux, Darwin, FreeBSD, …
}

func goArch(m string) string {
	switch m {
	case "x86_64", "amd64":
		return "amd64"
	case "aarch64", "arm64", "aarch64_be":
		return "arm64"
	case "i386", "i486", "i586", "i686":
		return "386"
	}
	if strings.HasPrefix(m, "armv") {
		return "arm"
	}
	return strings.ToLower(m)
}

// forkInstall offers this vmchamp to host as ~/.local/bin/vmchamp, asking
// unless yes; an existing program there is used. It returns the full path.
func forkInstall(ctx context.Context, w io.Writer, host string, yes bool, ask func(q string) (bool, error)) (string, error) {
	t, err := forkProbe(ctx, host)
	if err != nil {
		return "", fmt.Errorf("%s has no vmchamp, and fork could not check its system (%v): install vmchamp there, or name it with --vmchamp", host, err)
	}
	path := strings.TrimSuffix(t.home, "/") + "/.local/bin/vmchamp"
	switch t.state {
	case "program":
		fmt.Fprintf(w, "using %s on %s%s\n", forkBinShown, host, ui.Aside("not in the PATH of ssh's commands there"))
		return path, nil
	case "other":
		return "", fmt.Errorf("%s has no vmchamp, and its %s is no program (fork never replaces it): remove it there, or name a vmchamp with --vmchamp", host, forkBinShown)
	case "none":
	default:
		return "", fmt.Errorf("%s has no vmchamp, and what it said of %s does not read (%q)", host, forkBinShown, t.state)
	}
	if t.goos != runtime.GOOS || t.goarch != runtime.GOARCH {
		return "", fmt.Errorf("%s has no vmchamp, and this one (%s/%s) does not run there (%s/%s): install vmchamp there, or name it with --vmchamp",
			host, runtime.GOOS, runtime.GOARCH, t.goos, t.goarch)
	}
	exe, err := forkSelf()
	if err != nil {
		return "", fmt.Errorf("the file of this vmchamp: %w", err)
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", fmt.Errorf("the file of this vmchamp: %w", err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", err
	}
	what := "v" + version.Release()
	if version.Dev() {
		what = "a development build, " + version.String()
	}
	q := fmt.Sprintf("%s has no vmchamp. Install this one (%s, %s/%s, %s) as %s there?", host, what, runtime.GOOS, runtime.GOARCH, ui.Bytes(st.Size()), forkBinShown)
	if yes {
		fmt.Fprintln(w, q+ui.Aside("yes, --yes"))
	} else {
		ok, err := ask(q)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", errNotInstalled
		}
	}

	task := forkTask("vmchamp")
	task.Phase("sending to %s", host)
	in := &countReader{r: bufio.NewReader(f), on: func(n int64) { task.Detail(ui.Bytes(n) + " of " + ui.Bytes(st.Size())) }}
	var out bytes.Buffer
	err = forkSSH(ctx, host, forkScript(forkInstallScript, strconv.FormatInt(st.Size(), 10)), in, &out)
	task.Stop()
	res := map[string]string{}
	for _, line := range strings.Split(out.String(), "\n") {
		if rest, ok := strings.CutPrefix(line, "vmchamp-install "); ok {
			k, v, _ := strings.Cut(rest, " ")
			res[k] = v
		}
	}
	if _, ok := res["exists"]; ok {
		// One appeared meanwhile: never replaced, used.
		fmt.Fprintf(w, "%s has %s now: using it\n", host, forkBinShown)
		return path, nil
	}
	got, ok := res["ok"]
	if !ok {
		why := "the connection broke"
		switch {
		case res["short"] != "":
			why = fmt.Sprintf("%s of %d bytes came", res["short"], st.Size())
		case hasKey(res, "broken"):
			why = "it does not run there: " + res["broken"]
		case err != nil:
			why = err.Error()
		}
		return "", fmt.Errorf("could not install vmchamp on %s (%s): nothing is at %s there", host, why, forkBinShown)
	}
	if want := "vmchamp " + version.String(); got != want {
		return "", fmt.Errorf("%s on %s says %q, not %q", forkBinShown, host, got, want)
	}
	fmt.Fprintf(w, "installed vmchamp %s on %s as %s\n", version.String(), host, forkBinShown)
	if login := res["login"]; login != path {
		if login == "" {
			ui.Hint(w, "~/.local/bin is not in your PATH on %s", host)
		} else {
			ui.Hint(w, "vmchamp in a shell on %s runs %s, not the one just installed", host, login)
		}
	}
	return path, nil
}

func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

type countReader struct {
	r  io.Reader
	n  int64
	on func(int64)
}

func (c *countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n += int64(n)
	if n > 0 {
		c.on(c.n)
	}
	return n, err
}

// notFoundFilter drops the shell's "vmchamp: not found" line from ssh's
// stderr: fork reports that itself and offers to install it.
type notFoundFilter struct {
	w   io.Writer
	buf []byte
}

func (f *notFoundFilter) Write(b []byte) (int, error) {
	f.buf = append(f.buf, b...)
	for {
		i := bytes.IndexByte(f.buf, '\n')
		if i < 0 {
			return len(b), nil
		}
		line := f.buf[:i+1]
		if !notFoundLine(string(line)) {
			if _, err := f.w.Write(line); err != nil {
				return len(b), err
			}
		}
		f.buf = f.buf[i+1:]
	}
}

// Flush writes what is left without a newline.
func (f *notFoundFilter) Flush() {
	if len(f.buf) > 0 && !notFoundLine(string(f.buf)) {
		f.w.Write(f.buf)
	}
	f.buf = nil
}

func notFoundLine(l string) bool {
	l = strings.TrimSpace(l)
	if l == "vmchamp internal: for vmchamp's own use" {
		// An older vmchamp without fork-receive (fork says so).
		return true
	}
	return strings.Contains(l, "vmchamp") && (strings.HasSuffix(l, ": not found") || strings.HasSuffix(l, ": command not found") || strings.HasSuffix(l, "Command not found."))
}
