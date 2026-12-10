package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/wubbl0rz/VmChamp/internal/bridge"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/secret"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

var ansiRe = regexp.MustCompile("\x1b\\[[0-9;?]*[a-zA-Z]")

func plain(s string) string { return ansiRe.ReplaceAllString(s, "") }

// addSecret is vmchamp secret add NAME SOURCE --comment COMMENT.
func addSecret(w io.Writer, p *project.Project, name, src, comment string) error {
	e, err := secretEntry(name, []string{src}, false, comment)
	if err != nil {
		return err
	}
	return secretAdd(w, p, e)
}

// add with a keyring or rbw reference, or a command: stored as given
// (a program by name made absolute, under ~), shown as its source; a
// keyring or rbw not there now only warns; a program a machine can
// write, or a bad reference, is refused.
func TestSecretAddSources(t *testing.T) {
	p, home := secretHome(t)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path="+filepath.Join(home, "nobus"))
	bin := filepath.Join(home, "bin")
	os.MkdirAll(bin, 0o700)
	os.WriteFile(filepath.Join(bin, "get-db"), []byte("#!/bin/sh\necho x\n"), 0o700)
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	var w bytes.Buffer
	add := func(name string, src []string, cmd bool) error {
		w.Reset()
		e, err := secretEntry(name, src, cmd, "")
		if err != nil {
			return err
		}
		return secretAdd(&w, p, e)
	}
	if err := add("kp", []string{"keyring:Title=npm token"}, false); err != nil || !strings.Contains(w.String(), "keyring") || !strings.Contains(w.String(), "a request for kp fails until that changes") {
		t.Errorf("keyring: %v\n%s", err, w.String())
	}
	if err := add("bw", []string{"rbw:npm#username"}, false); err != nil || !strings.Contains(w.String(), "rbw: not installed") {
		t.Errorf("rbw: %v\n%s", err, w.String())
	}
	if err := add("db", []string{"get-db", "--field", "pass word"}, true); err != nil || !strings.Contains(plain(w.String()), "added db · ~/bin/get-db --field 'pass word'") {
		t.Errorf("cmd: %v\n%s", err, w.String())
	}
	_, es, _ := loadSecrets(p)
	want := []secret.Entry{{Name: "bw", From: "rbw:npm#username"}, {Name: "db", Cmd: []string{"~/bin/get-db", "--field", "pass word"}}, {Name: "kp", From: "keyring:Title=npm token"}}
	if !reflect.DeepEqual(es, want) {
		t.Errorf("%+v", es)
	}
	w.Reset()
	writeSecretOverview(&w, p, es, bridge.SecretState{}, time.Now())
	if out := plain(w.String()); !strings.Contains(out, "rbw:npm#username") || !strings.Contains(out, "~/bin/get-db --field 'pass word'") {
		t.Errorf("overview:\n%s", out)
	}
	// A program in the project dir (a machine writes there), a missing
	// one, a bad reference: refused.
	os.WriteFile(filepath.Join(p.Dir, "get"), []byte("#!/bin/sh\n"), 0o700)
	for _, c := range []struct {
		src  []string
		cmd  bool
		want string
	}{
		{[]string{filepath.Join(p.Dir, "get")}, true, "which a machine can write"},
		{[]string{"no-such-program"}, true, "no such program"},
		{[]string{"~/bin/none"}, true, "no such file"},
		{[]string{"rbw:-x"}, false, "must not start with -"},
		{[]string{"keyring:Title"}, false, "ATTR=VALUE"},
	} {
		if err := add("bad", c.src, c.cmd); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: %v, want %q", c.src, err, c.want)
		}
	}
}

func TestSecretCompleteSources(t *testing.T) {
	p, _ := secretHome(t)
	t.Chdir(p.Dir)
	t.Setenv("DOCKER_HOST", "unix://"+filepath.Join(t.TempDir(), "none.sock"))
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{"add", "x", "k"}, "keyring:\t"},
		{[]string{"add", "x", "rb"}, "rbw:\t"},
		{[]string{"add", "x", ""}, "\tfiles\n"},
		{[]string{"add", "x", "./a"}, "\tfiles\n"},
		{[]string{"add", "x", "keyring:Ti"}, ""},
		{[]string{"add", "x", "--cmd", "-"}, "--\t"},
		{[]string{"add", "x", "--cmd", "--", ""}, "\tfiles\n"},
		{[]string{"add", "x", "--cmd", "--", "/bin/x", "-"}, ""},
		{[]string{"add", "-"}, "--cmd\t"},
	} {
		var w bytes.Buffer
		secretComplete(context.Background(), &w, c.words)
		if got := w.String(); c.want == "" && got != "" || c.want != "" && !strings.Contains(got, c.want) {
			t.Errorf("%q: %q, want %q", c.words, got, c.want)
		}
	}
}

// secretHome is an isolated project with HOME of its own.
func secretHome(t *testing.T) (*project.Project, string) {
	t.Helper()
	p := isolatedProject(t)
	p.Name = "app"
	home, _ := filepath.EvalSymlinks(t.TempDir())
	t.Setenv("HOME", home)
	return p, home
}

func TestSecretAddRm(t *testing.T) {
	p, home := secretHome(t)
	tok := filepath.Join(home, ".config/gh/token")
	os.MkdirAll(filepath.Dir(tok), 0o700)
	os.WriteFile(tok, []byte("t"), 0o600)
	var w bytes.Buffer
	if err := addSecret(&w, p, "gh-token", tok, "GitHub token for releases"); err != nil {
		t.Fatal(err)
	}
	if out := plain(w.String()); !strings.Contains(out, "app  added gh-token · ~/.config/gh/token") || !strings.Contains(out, "vmchamp-secret gh-token") {
		t.Errorf("add said:\n%s", out)
	}
	_, es, err := loadSecrets(p)
	if err != nil || len(es) != 1 || !reflect.DeepEqual(es[0], secret.Entry{Name: "gh-token", Path: "~/.config/gh/token", Comment: "GitHub token for releases"}) {
		t.Fatalf("%+v %v", es, err)
	}
	// Missing: a warning. In the project dir: refused. Bad names,
	// comments: refused.
	w.Reset()
	if err := addSecret(&w, p, "later", "~/not-yet", ""); err != nil || !strings.Contains(w.String(), "does not exist yet") {
		t.Errorf("missing: %v\n%s", err, w.String())
	}
	os.WriteFile(filepath.Join(p.Dir, "creds"), []byte("x"), 0o600)
	if err := addSecret(&w, p, "in", filepath.Join(p.Dir, "creds"), ""); err == nil || !strings.Contains(err.Error(), "which a machine can write") {
		t.Errorf("in the project: %v", err)
	}
	if err := addSecret(&w, p, "Bad", tok, ""); err == nil {
		t.Error("bad name taken")
	}
	if err := addSecret(&w, p, "c", tok, "a\x1bb"); err == nil {
		t.Error("control in a comment taken")
	}
	if err := addSecret(&w, p, "u", "~user/x", ""); err == nil {
		t.Error("~user taken")
	}
	// Network all: a warning.
	s := settings.Defaults(settings.DetectHost())
	s.Network = "all"
	mustSave(t, p, &s)
	w.Reset()
	if err := addSecret(&w, p, "gh-token", tok, "new comment"); err != nil || !strings.Contains(plain(w.String()), "app  replaced gh-token") || !strings.Contains(w.String(), "has network all") {
		t.Errorf("replace, all: %v\n%s", err, w.String())
	}
	w.Reset()
	if err := secretRm(&w, p, "gh-token"); err != nil || !strings.Contains(plain(w.String()), "app  removed gh-token") {
		t.Errorf("rm: %v %s", err, w.String())
	}
	if err := secretRm(&w, p, "gh-token"); err == nil {
		t.Error("rm twice")
	}
	if err := secretRm(&w, p, "later"); err != nil {
		t.Fatal(err)
	}
	if path, _ := p.SecretsFile(); fileExists(path) {
		t.Error("an empty list left its file")
	}
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

var testNow = time.Date(2026, 12, 9, 16, 42, 22, 0, time.Local)

func testPending() []pendingQ {
	return []pendingQ{
		{bridge.Question{ID: "4711", Machine: "app", Network: "filtered", Name: "gh-token", Comment: "GitHub token for releases", Path: homeDir() + "/.config/gh/token",
			Asked: time.Date(2026, 12, 9, 16, 42, 10, 0, time.Local), Deadline: time.Date(2026, 12, 9, 16, 44, 10, 0, time.Local)}, "/s1"},
		{bridge.Question{ID: "93", Machine: "web", Network: "all", Name: "npm", Comment: "npm publish token", Path: "/opt/npm/token", Claim: "npm publish",
			Asked: time.Date(2026, 12, 9, 16, 41, 2, 0, time.Local), Deadline: time.Date(2026, 12, 9, 16, 43, 2, 0, time.Local)}, "/s2"},
	}
}

// The picker as it shows at 100 and 70 columns; keys answer the chosen
// row; Esc ends it.
func TestPendingPicker(t *testing.T) {
	_, home := secretHome(t)
	_ = home
	var answered []string
	pk := pendingPicker(testPending, func(q pendingQ, c bridge.Choice) error {
		answered = append(answered, q.sock+" "+q.ID+" "+string(c))
		return nil
	}, func() time.Time { return testNow })
	pk.SetWidth(100)
	rows := pk.Rows()
	got := plain(strings.Join(pk.Frame(rows), "\n"))
	want := `pending secret requests · newest first

  › 16:42:10  app  gh-token  GitHub token for releases  ~/.config/gh/token
    16:41:02  web  npm       npm publish token          /opt/npm/token

    app (network filtered) wants gh-token: asked 12 s ago, waits 108 s more

    ↑↓ choose · o once · t 10 min · s until stop · n deny · Esc back`
	if got != want {
		t.Errorf("100 columns:\n%s\nwant:\n%s", got, want)
	}
	pk.SetWidth(70)
	pk.Key(rows, "down")
	got = plain(strings.Join(pk.Frame(rows), "\n"))
	want = `pending secret requests · newest first

    16:42:10  app  gh-token  GitHub token for releases  ~/.config/gh…
  › 16:41:02  web  npm       npm publish token          /opt/npm/tok…

    web (network all) wants npm: asked 80 s ago, waits 40 s more; th…

    ↑↓ choose · o once · t 10 min · s until stop · n deny · Esc back`
	if got != want {
		t.Errorf("70 columns:\n%s\nwant:\n%s", got, want)
	}
	for _, line := range strings.Split(got, "\n") {
		if n := len([]rune(line)); n > 69 {
			t.Errorf("line of %d runes at 70 columns: %q", n, line)
		}
	}
	pk.Key(rows, "x") // no answer
	pk.Key(rows, "t")
	if len(answered) != 1 || answered[0] != "/s2 93 10m" {
		t.Errorf("answered %q", answered)
	}
	if f := plain(strings.Join(pk.Frame(rows), "\n")); !strings.Contains(f, "allowed npm to web for 10 min") {
		t.Errorf("no outcome:\n%s", f)
	}
	pk.Key(rows, "up")
	pk.Key(rows, "n")
	if answered[1] != "/s1 4711 deny" {
		t.Errorf("answered %q", answered)
	}
	if !pk.Key(rows, "esc") || !pk.Key(rows, "q") {
		t.Error("Esc and q do not end it")
	}
	// Empty.
	empty := pendingPicker(func() []pendingQ { return nil }, nil, time.Now)
	empty.SetWidth(100)
	if f := plain(strings.Join(empty.Frame(empty.Rows()), "\n")); !strings.Contains(f, "no pending requests") {
		t.Errorf("empty:\n%s", f)
	}
}

func TestPendingList(t *testing.T) {
	var w bytes.Buffer
	writePendingList(&w, testPending(), testNow)
	want := `  ID    ASKED     MACHINE  NAME      COMMENT
  4711  16:42:10  app      gh-token  GitHub token for releases
  93    16:41:02  web      npm       npm publish token
answer in the desktop notice, or run vmchamp secret pending at a terminal
`
	if got := plain(w.String()); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	w.Reset()
	writePendingList(&w, nil, testNow)
	if w.String() != "no pending requests\n" {
		t.Errorf("empty: %q", w.String())
	}
}

func TestSecretOverview(t *testing.T) {
	_, home := secretHome(t)
	p := project.At(filepath.Join(home, "src/app"))
	p.Name = "app"
	es := []secret.Entry{{Name: "gh-token", Path: "~/.config/gh/token", Comment: "GitHub token for releases"}, {Name: "npm", Path: "~/.npmrc"}}
	st := bridge.SecretState{Grants: []bridge.Grant{{Name: "gh-token", Until: testNow.Add(6*time.Minute + 30*time.Second)}}, Pending: make([]bridge.Question, 2)}
	var w bytes.Buffer
	writeSecretOverview(&w, p, es, st, testNow)
	want := `secrets of app (~/src/app)
  gh-token  ~/.config/gh/token  GitHub token for releases  allowed 7 min more
  npm       ~/.npmrc
2 requests pending: vmchamp secret pending
`
	if got := plain(w.String()); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	w.Reset()
	writeSecretOverview(&w, p, nil, bridge.SecretState{Grants: []bridge.Grant{}}, testNow)
	if got := plain(w.String()); got != "app has no secrets · vmchamp secret add NAME PATH\n" {
		t.Errorf("none: %q", got)
	}
	if g := grantNote(bridge.Grant{Stop: true}, testNow); g != "allowed until the machine stops" {
		t.Error(g)
	}
}

// Without a terminal, pending lists and answers nothing (no bridges
// here: none pending), exit 0.
func TestSecretPendingNoTerminal(t *testing.T) {
	isolatedProject(t)
	out, errOut, code := runMain(t, "secret", "pending")
	if code != 0 || out != "no pending requests\n" {
		t.Errorf("exit %d, %q %q", code, out, errOut)
	}
	if _, errOut, code := runMain(t, "secret", "pending", "x"); code != 2 || !strings.Contains(errOut, "takes no arguments") {
		t.Errorf("pending x: %d %s", code, errOut)
	}
	if _, errOut, code := runMain(t, "secret", "rm", "--comment", "x", "a"); code != 2 || !strings.Contains(errOut, "--comment is add's") {
		t.Errorf("rm --comment: %d %s", code, errOut)
	}
}
