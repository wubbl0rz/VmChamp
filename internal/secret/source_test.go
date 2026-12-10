package secret

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseKeyring(t *testing.T) {
	for ref, want := range map[string]map[string]string{
		"keyring:Title=npm":                     {"Title": "npm"},
		"keyring:Title=npm token,UserName=me":   {"Title": "npm token", "UserName": "me"},
		`keyring:Title=a\,b\\c,xdg:schema=x.y`:  {"Title": `a,b\c`, "xdg:schema": "x.y"},
		"keyring:URL=https://x.org/?a=b":        {"URL": "https://x.org/?a=b"},
		"keyring:service=postgres,user=app":     {"service": "postgres", "user": "app"},
		"keyring:Title=ünïcode 👍,Path=Root/Dev": {"Title": "ünïcode 👍", "Path": "Root/Dev"},
	} {
		got, err := ParseKeyring(ref)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("%s: %v %v", ref, got, err)
			continue
		}
		if back, _ := ParseKeyring(KeyringRef(got)); !reflect.DeepEqual(back, want) {
			t.Errorf("%s: round trip %q gives %v", ref, KeyringRef(got), back)
		}
	}
	for _, bad := range []string{"keyring:", "keyring:Title", "keyring:=x", "keyring:Title=", "keyring:a b=x",
		"keyring:Title=x,Title=y", `keyring:Title=x\`, "keyring:Title=x,", "rbw:x"} {
		if a, err := ParseKeyring(bad); err == nil {
			t.Errorf("%q accepted: %v", bad, a)
		}
	}
}

func TestParseRbw(t *testing.T) {
	for ref, want := range map[string][2]string{
		"rbw:npm":             {"npm", ""},
		"rbw:npm#username":    {"npm", "username"},
		"rbw:C# key#password": {"C# key", "password"},
		"rbw:a b/c":           {"a b/c", ""},
	} {
		n, f, err := ParseRbw(ref)
		if err != nil || n != want[0] || f != want[1] {
			t.Errorf("%s: %q %q %v", ref, n, f, err)
		}
	}
	// Never an option of rbw's: a name or field starting with -.
	for _, bad := range []string{"rbw:", "rbw:#x", "rbw:x#", "rbw:-x", "rbw:--help", "rbw:x#-y", "keyring:a=b"} {
		if n, f, err := ParseRbw(bad); err == nil {
			t.Errorf("%q accepted: %q %q", bad, n, f)
		}
	}
}

func TestCheckFromCmd(t *testing.T) {
	for _, f := range []string{"keyring:Title=x", "rbw:x"} {
		if err := CheckFrom(f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
	for _, f := range []string{"pass:x", "op://a/b/c", "keyring:Title=a\nb", "rbw:x\x1b", "/a/b"} {
		if err := CheckFrom(f); err == nil {
			t.Errorf("%q accepted", f)
		}
	}
	for _, c := range [][]string{{"/usr/bin/vault", "kv", "get", "-field=x", "a"}, {"~/bin/get"}, {"/x", ""}} {
		if err := CheckCmd(c); err != nil {
			t.Errorf("%q: %v", c, err)
		}
	}
	for _, c := range [][]string{nil, {}, {"vault", "kv"}, {"./get"}, {"/x", "a\nb"}, {"/x\x00"}, make([]string, MaxArgs+1)} {
		if err := CheckCmd(c); err == nil {
			t.Errorf("%q accepted", c)
		}
	}
}

func TestFormatParseSources(t *testing.T) {
	es := []Entry{
		{Name: "a", Path: "~/t"},
		{Name: "b", From: `keyring:Title=a\,b "q"`, Comment: "kp"},
		{Name: "c", From: "rbw:npm#password"},
		{Name: "d", Cmd: []string{"~/bin/get", "a b", `"q"\`, "-x"}},
	}
	b := Format(es)
	got, err := Parse(b)
	if err != nil || !reflect.DeepEqual(got, es) {
		t.Fatalf("%+v %v\n%s", got, err, b)
	}
	for i, k := range []string{KindFile, KindKeyring, KindRbw, KindCmd} {
		if got[i].Kind() != k {
			t.Errorf("%s: kind %s, want %s", got[i].Name, got[i].Kind(), k)
		}
	}
	if s := got[3].Source(); s != `~/bin/get 'a b' '"q"\' -x` {
		t.Errorf("source %s", s)
	}
	for _, bad := range []string{
		"[x]\npath = \"/a\"\nfrom = \"rbw:x\"\n",  // two sources
		"[x]\nfrom = \"rbw:x\"\ncmd = [\"/a\"]\n", // two sources
		"[x]\ncomment = \"c\"\n",                  // none
		"[x]\ncmd = []\n",                         // empty command
		"[x]\nfrom = \"pass:x\"\n",                // unknown kind
		"[x]\ncmd = [\"get\"]\n",                  // not absolute
	} {
		if _, err := Parse([]byte(bad)); err == nil {
			t.Errorf("accepted:\n%s", bad)
		}
	}
}

// script writes an executable shell script at path.
func script(t *testing.T, path, body string) string {
	t.Helper()
	write(t, path, "#!/bin/sh\n"+body, 0o700)
	return path
}

// env is an environ of m.
func env(m map[string]string) func() []string {
	return func() []string {
		var out []string
		for k, v := range m {
			out = append(out, k+"="+v)
		}
		return out
	}
}

func TestProgramRules(t *testing.T) {
	r, home, proj := rulesIn(t)
	good := script(t, filepath.Join(home, "bin", "get"), "echo hi\n")
	if p, err := r.program(good); err != nil || p != good {
		t.Fatalf("%q %v", p, err)
	}
	// In a dir a machine can write, or reached through one: refused.
	planted := script(t, filepath.Join(proj, "bin", "get"), "echo pwned\n")
	if _, err := r.program(planted); err == nil || !strings.Contains(err.Error(), "which a machine can write") {
		t.Errorf("planted: %v", err)
	}
	link := filepath.Join(home, "bin", "via")
	os.Symlink(planted, link)
	if _, err := r.program(link); err == nil {
		t.Error("a link into the project dir ran")
	}
	gw := script(t, filepath.Join(home, "gw", "get"), "")
	os.Chmod(gw, 0o770)
	if _, err := r.program(gw); err == nil || !strings.Contains(err.Error(), "writable by group") {
		t.Errorf("group-writable: %v", err)
	}
	noexec := filepath.Join(home, "bin", "noexec")
	write(t, noexec, "", 0o600)
	if _, err := r.program(noexec); err == nil || !strings.Contains(err.Error(), "not executable") {
		t.Errorf("not executable: %v", err)
	}
	opendir := filepath.Join(home, "open")
	script(t, filepath.Join(opendir, "get"), "")
	os.Chmod(opendir, 0o777)
	if _, err := r.program(filepath.Join(opendir, "get")); err == nil || !strings.Contains(err.Error(), "its dir") {
		t.Errorf("open dir: %v", err)
	}
}

// A PATH that holds a dir a machine can write (a project's bin, as
// direnv adds) never finds a program there: rbw is the next one.
func TestLookPathSkipsWritable(t *testing.T) {
	r, home, proj := rulesIn(t)
	script(t, filepath.Join(proj, "bin", "rbw"), "echo pwned\n")
	good := script(t, filepath.Join(home, "bin", "rbw"), "echo ok\n")
	r.Environ = env(map[string]string{"PATH": "bin:" + filepath.Join(proj, "bin") + ":" + filepath.Join(home, "bin")})
	if p, err := r.lookPath("rbw"); err != nil || p != good {
		t.Errorf("%q %v", p, err)
	}
	r.Environ = env(map[string]string{"PATH": filepath.Join(proj, "bin")})
	if p, err := r.lookPath("rbw"); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("only the project's: %q %v", p, err)
	}
}

func TestEnv(t *testing.T) {
	r, home, proj := rulesIn(t)
	m := map[string]string{"HOME": home, "PATH": "/usr/bin:.:" + filepath.Join(proj, "bin"), "LD_PRELOAD": "/x.so",
		"GNUPGHOME": filepath.Join(home, ".gnupg"), "PROMPT_COMMAND": "x", "XDG_RUNTIME_DIR": "/run/user/1"}
	r.Environ = env(m)
	got, err := r.env()
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"GNUPGHOME=" + filepath.Join(home, ".gnupg"), "HOME=" + home, "XDG_RUNTIME_DIR=/run/user/1", "PATH=/usr/bin"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q\nwant %q", got, want)
	}
	// A store or agent config in a dir a machine can write: refused
	// (gpg-agent.conf's pinentry-program would run the machine's program).
	for _, k := range []string{"GNUPGHOME", "PASSWORD_STORE_DIR", "SSH_AUTH_SOCK", "XDG_CONFIG_HOME"} {
		m2 := map[string]string{"HOME": home, k: filepath.Join(proj, ".x")}
		r.Environ = env(m2)
		if _, err := r.env(); err == nil || !strings.Contains(err.Error(), "which a machine can write") {
			t.Errorf("%s in the project: %v", k, err)
		}
	}
	// The bus of a D-Bus address, and a token whose text holds such a
	// path: refused too, and the error never shows the value.
	for k, v := range map[string]string{
		"DBUS_SESSION_BUS_ADDRESS": "unix:path=" + filepath.Join(proj, "bus") + ",guid=1",
		"BW_SESSION":               "t0ken-text:" + filepath.Join(proj, "x"),
	} {
		r.Environ = env(map[string]string{"HOME": home, k: v})
		_, err := r.env()
		if err == nil || !strings.Contains(err.Error(), "which a machine can write") || strings.Contains(err.Error(), "t0ken") {
			t.Errorf("%s=%s: %v", k, v, err)
		}
	}
}

// Check of a keyring entry never touches the keyring (no bus needed);
// Probe searches. Check's errors for other kinds than a file are
// HostErrors.
func TestCheckWithoutKeyring(t *testing.T) {
	r, _, proj := rulesIn(t)
	e := Entry{Name: "k", From: "keyring:Title=x"}
	if c, err := r.Check(e); err != nil || c.From != "keyring Title=x" {
		t.Errorf("%+v %v", c, err)
	}
	if err := r.Probe(e); err == nil || !strings.Contains(err.Error(), "no session bus") {
		t.Errorf("probe: %v", err)
	}
	script(t, filepath.Join(proj, "get"), "")
	_, err := r.Check(Entry{Name: "c", Cmd: []string{filepath.Join(proj, "get")}})
	if _, ok := errors.AsType[*HostError](err); !ok {
		t.Errorf("%v is no HostError", err)
	}
}

func TestReadCmd(t *testing.T) {
	r, home, _ := rulesIn(t)
	r.Environ = env(map[string]string{"HOME": home, "PATH": "/usr/bin:/bin", "LD_PRELOAD": "/x.so"})
	r.Extra = []string{"VMCHAMP_PROJECT=app"}
	out := filepath.Join(home, "seen")
	get := script(t, filepath.Join(home, "bin", "get"), `{ pwd; env | sort; echo "args:$*"; cat; } > `+out+`
printf 'tok\n'
`)
	e := Entry{Name: "db", Cmd: []string{"~/bin/get", "a b", "-x"}}
	c, err := r.Check(e)
	if err != nil || c.Prog != get || !strings.Contains(c.From, "your command "+get) {
		t.Fatalf("%+v %v", c, err)
	}
	b, err := r.Read(context.Background(), e, c)
	if err != nil || string(b) != "tok\n" {
		t.Fatalf("%q %v", b, err)
	}
	seen, _ := os.ReadFile(out)
	for _, want := range []string{"/\n", "VMCHAMP_SECRET=db\n", "VMCHAMP_PROJECT=app\n", "HOME=" + home + "\n", "args:a b -x\n"} {
		if !strings.Contains(string(seen), want) {
			t.Errorf("no %q in\n%s", want, seen)
		}
	}
	if strings.Contains(string(seen), "LD_PRELOAD") {
		t.Errorf("LD_PRELOAD passed:\n%s", seen)
	}
	// The program changed after the question: refused.
	if _, err := r.Read(context.Background(), e, Checked{Prog: "/other"}); err == nil || !strings.Contains(err.Error(), "changed while asking") {
		t.Errorf("changed: %v", err)
	}
}

// A failing command's stderr goes into the error (for the host's log)
// without the value: a script that echoes the secret on stderr leaks
// nothing. The error is a HostError: a machine never sees its text.
func TestReadCmdFails(t *testing.T) {
	r, home, _ := rulesIn(t)
	r.Environ = env(map[string]string{"HOME": home, "PATH": "/usr/bin:/bin"})
	run := func(body string) error {
		t.Helper()
		script(t, filepath.Join(home, "bin", "get"), body)
		e := Entry{Name: "db", Cmd: []string{filepath.Join(home, "bin", "get")}}
		c, err := r.Check(e)
		if err != nil {
			t.Fatal(err)
		}
		b, err := r.Read(context.Background(), e, c)
		if err == nil {
			t.Fatalf("no error, gave %q", b)
		}
		if _, ok := errors.AsType[*HostError](err); !ok {
			t.Errorf("%v is no HostError", err)
		}
		return err
	}
	err := run("printf 's3cr3t-value'; echo 'error: bad token s3cr3t-value for vault' >&2; exit 3\n")
	if strings.Contains(err.Error(), "s3cr3t") || !strings.Contains(err.Error(), "bad token [cut] for vault") || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("leak or no reason: %v", err)
	}
	if err := run("exit 0\n"); !strings.Contains(err.Error(), "gave nothing") {
		t.Errorf("empty: %v", err)
	}
	if err := run("head -c 70000 /dev/zero\n"); !strings.Contains(err.Error(), "more than 64 KiB") {
		t.Errorf("big: %v", err)
	}
	readWait = 300 * time.Millisecond
	defer func() { readWait = ReadWait }()
	if err := run("sleep 5\n"); !strings.Contains(err.Error(), "took longer") {
		t.Errorf("slow: %v", err)
	}
}

func TestReadRbw(t *testing.T) {
	r, home, _ := rulesIn(t)
	bin := filepath.Join(home, "bin")
	r.Environ = env(map[string]string{"HOME": home, "PATH": bin + ":/usr/bin:/bin"})
	script(t, filepath.Join(bin, "rbw"), `echo "$*" > `+filepath.Join(home, "args")+`
printf 'pw\n'
`)
	for ref, args := range map[string]string{"rbw:npm": "get -- npm", "rbw:-npm": "", "rbw:my key#username": "get --field username -- my key"} {
		e := Entry{Name: "x", From: ref}
		c, err := r.Check(e)
		if args == "" {
			if err == nil {
				t.Errorf("%s accepted", ref)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%s: %v", ref, err)
		}
		b, err := r.Read(context.Background(), e, c)
		if err != nil || string(b) != "pw" {
			t.Errorf("%s: %q %v", ref, b, err)
		}
		if got, _ := os.ReadFile(filepath.Join(home, "args")); strings.TrimSpace(string(got)) != args {
			t.Errorf("%s: args %q, want %q", ref, got, args)
		}
	}
	r.Environ = env(map[string]string{"HOME": home, "PATH": "/nonexistent"})
	if _, err := r.Check(Entry{Name: "x", From: "rbw:npm"}); !errors.Is(err, ErrNotInstalled) {
		t.Errorf("no rbw: %v", err)
	}
}

func TestStderrLine(t *testing.T) {
	for _, c := range []struct{ stderr, value, want string }{
		{"\n\n  first line\nsecond", "", "first line"},
		{"token abcd1234 bad", "abcd1234\n", "token [cut] bad"},
		{"line2 of key here", "line1\nline2 of key\n", "[cut] here"},
		{"x\x1b[31mred\x1b[0m", "", "x[31mred[0m"},
		{strings.Repeat("a", 400), "", strings.Repeat("a", 300) + "…"},
	} {
		if got := StderrLine([]byte(c.stderr), []byte(c.value)); got != c.want {
			t.Errorf("%q: %q, want %q", c.stderr, got, c.want)
		}
	}
}
