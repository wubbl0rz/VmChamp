package main

// fork's offer to a target without vmchamp: this binary, sent over ssh
// to ~/.local/bin/vmchamp there (where the README installs it), if the
// target runs the same OS and architecture. Never over a file that is
// there: a program at that path is used as it is.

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

// forkBinShown is where fork puts its binary on the target, in the
// home of the user ssh logs in as: as the messages name it.
const forkBinShown = "~/.local/bin/vmchamp"

// forkSSH runs remote, a command line for the target user's shell, on
// host over ssh: in its stdin (nil: none), out its stdout, ssh's
// messages to stderr. A var for the tests.
var forkSSH = func(ctx context.Context, host, remote string, in io.Reader, out io.Writer) error {
	cmd := exec.CommandContext(ctx, "ssh", "-T", "-o", "ServerAliveInterval=15", "--", host, remote)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, out, os.Stderr
	return cmd.Run()
}

// forkSelf is the file of this vmchamp, the one fork offers. A var for
// the tests.
var forkSelf = os.Executable

// forkTask is the line the binary's way to the target shows. A var for
// the tests.
var forkTask = func(name string) *ui.Task { return ui.NewTask(name, time.Now()) }

// forkMissingError: ssh found no vmchamp on the target (the shell's
// exit 127, command not found).
type forkMissingError struct{ msg string }

func (e *forkMissingError) Error() string { return e.msg }

// forkReach is send (fork's stream to the target's vmchamp, named as
// --vmchamp names it). When the target has none and --vmchamp was not
// given, it offers this vmchamp (forkInstall: ask the question, nil
// without a terminal) and sends again with the one there.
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

// forkUpgrade is the fix for an older vmchamp (as --vmchamp names it)
// on host: its self upgrade, run there. fork never replaces it itself.
func forkUpgrade(host, vmchamp string) string {
	return ui.Cyan(shellWord(vmchamp)+" self upgrade") + " · on " + host
}

// forkTarget is what the probe found on the target.
type forkTarget struct {
	goos, goarch string // as Go names them
	state        string // of ~/.local/bin/vmchamp: "program", "other" (no program), "none"
	home         string
}

// forkProbeScript says the target's system, its user's home and what is
// at ~/.local/bin/vmchamp, on a line of its own (whatever a shell's
// startup prints besides).
const forkProbeScript = `f="$HOME/.local/bin/vmchamp"
if [ -f "$f" ] && [ -x "$f" ]; then s=program
elif [ -e "$f" ] || [ -L "$f" ]; then s=other
else s=none; fi
printf 'vmchamp-probe %s %s %s %s\n' "$(uname -s)" "$(uname -m)" "$s" "$HOME"`

// forkInstallScript puts the binary from stdin, $1 bytes, in place as
// ~/.local/bin/vmchamp: into a temp file beside it, checked (the size,
// it runs: --version) before it is linked into place. ln never replaces
// a file: one that came meanwhile stays (and is used). A transfer that
// broke leaves nothing there. Then where a login shell finds vmchamp.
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

// forkScript is the command line that runs script with sh there, args
// its $1…: sh whatever the user's login shell is.
func forkScript(script string, args ...string) string {
	s := "sh -c " + shq.Quote(script) + " sh"
	for _, a := range args {
		s += " " + shq.Quote(a)
	}
	return s
}

// forkProbe asks host what forkTarget holds.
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

// goOS is uname -s as Go's GOOS names it.
func goOS(s string) string {
	return strings.ToLower(s) // Linux, Darwin, FreeBSD, …
}

// goArch is uname -m as Go's GOARCH names it.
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

// forkInstall offers host, which has no vmchamp on the PATH of ssh's
// commands, this one as ~/.local/bin/vmchamp: asked by ask unless yes.
// A program there already is used. It returns the full path of the
// vmchamp there.
func forkInstall(ctx context.Context, w io.Writer, host string, yes bool, ask func(q string) (bool, error)) (string, error) {
	t, err := forkProbe(ctx, host)
	if err != nil {
		return "", fmt.Errorf("%s has no vmchamp, and what it runs could not be asked (%v): install vmchamp there, or name it with --vmchamp", host, err)
	}
	path := strings.TrimSuffix(t.home, "/") + "/.local/bin/vmchamp"
	switch t.state {
	case "program":
		fmt.Fprintf(w, "%s has no vmchamp on the PATH of ssh's commands: using %s there\n", host, forkBinShown)
		return path, nil
	case "other":
		return "", fmt.Errorf("%s has no vmchamp, and %s there is no program: look at it there (fork never replaces it), or name a vmchamp with --vmchamp", host, forkBinShown)
	case "none":
	default:
		return "", fmt.Errorf("%s has no vmchamp, and what it said of %s does not read (%q)", host, forkBinShown, t.state)
	}
	if t.goos != runtime.GOOS || t.goarch != runtime.GOARCH {
		return "", fmt.Errorf("%s has no vmchamp, and this one (%s/%s) does not run there (%s/%s): install vmchamp there as the README says (Install), or name it with --vmchamp",
			host, runtime.GOOS, runtime.GOARCH, t.goos, t.goarch)
	}
	exe, err := forkSelf()
	if err != nil {
		return "", fmt.Errorf("this vmchamp's file: %w", err)
	}
	f, err := os.Open(exe)
	if err != nil {
		return "", fmt.Errorf("this vmchamp's file: %w", err)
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
			return "", fmt.Errorf("nothing forked: %s has no vmchamp; install vmchamp there as the README says, or name it with --vmchamp", host)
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
		// One came meanwhile: never replaced, used.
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
		return "", fmt.Errorf("installing vmchamp on %s failed (%s): nothing is at %s there", host, why, forkBinShown)
	}
	if want := "vmchamp " + version.String(); got != want {
		return "", fmt.Errorf("%s there says %q, not %q: look at it there", forkBinShown, got, want)
	}
	fmt.Fprintf(w, "installed vmchamp %s on %s as %s\n", version.String(), host, forkBinShown)
	if login := res["login"]; login != path {
		if login == "" {
			ui.Problem(w, ui.KindHint, "~/.local/bin is not in your PATH on "+host+"; better add it to your shell's config there:", `export PATH="$HOME/.local/bin:$PATH"`)
		} else {
			ui.Hint(w, "a login shell on %s finds %s first, not %s", host, login, forkBinShown)
		}
	}
	return path, nil
}

// hasKey tells whether m has k.
func hasKey(m map[string]string, k string) bool {
	_, ok := m[k]
	return ok
}

// countReader is r that tells on the bytes read so far.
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

// notFoundFilter passes ssh's stderr on to w a line at a time, without
// the shell's "vmchamp: not found" (or "command not found") line: fork
// says itself that vmchamp is missing there and offers to install it.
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
	return strings.Contains(l, "vmchamp") && (strings.HasSuffix(l, ": not found") || strings.HasSuffix(l, ": command not found") || strings.HasSuffix(l, "Command not found."))
}
