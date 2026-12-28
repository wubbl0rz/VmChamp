package bridge

import (
	"encoding/base64"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func open(p string) string { return Prefix + "open " + b64(p) }

func TestParse(t *testing.T) {
	long := "/work/" + strings.Repeat("a", MaxPath-len("/work/"))
	for _, tc := range []struct {
		name, line string
		want       string // the path, "" for ready
		err        error  // ErrNoise, or errAny for any other
	}{
		{"ready", Prefix + "ready 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", "", nil},
		{"rebooted", Prefix + "rebooted 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", "", nil},
		{"open", open("/work/x"), "/work/x", nil},
		{"open root", open("/work"), "/work", nil},
		{"open home", open("/home/u/a b#c?d%e é"), "/home/u/a b#c?d%e é", nil},
		{"MaxPath", open(long), long, nil},
		{"open id", open("/work/x") + " 4711", "/work/x", nil},
		{"MaxID", open("/work/x") + " " + strings.Repeat("9", MaxID), "/work/x", nil},
		{"editor", open("/work/x") + " 1 zed", "/work/x", nil},
		{"ask", open("/work/x") + " 1 " + Ask, "/work/x", nil},
		{"outside /work", open("/etc/passwd"), "/etc/passwd", nil},
		{"slash", open("/"), "/", nil},
		{"home of another", open("/home/uu"), "/home/uu", nil},

		{"no prefix", "hello from .bashrc", "", ErrNoise},
		{"empty", "", "", ErrNoise},
		{"wrong version", "vmchamp2 open " + b64("/work/x"), "", ErrNoise},
		{"no space", "vmchamp1", "", ErrNoise},
		{"leading space", " " + open("/work/x"), "", ErrNoise},

		{"ready without boot", Prefix + "ready", "", errAny},
		{"ready with space", Prefix + "ready ", "", errAny},
		{"ready CR", Prefix + "ready 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0\r", "", errAny},
		{"boot upper", Prefix + "ready 0F1E2D3C-4B5A-6978-8796-A5B4C3D2E1F0", "", errAny},
		{"boot short", Prefix + "ready 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f", "", errAny},
		{"boot dashes", Prefix + "ready 0f1e2d3c4-b5a-6978-8796-a5b4c3d2e1f0", "", errAny},
		{"boot shell", Prefix + "rebooted 0f1e2d3c-4b5a-6978-8796-a5b4c3d2;rm", "", errAny},
		{"rebooted without boot", Prefix + "rebooted", "", errAny},
		{"unknown request", Prefix + "exec " + b64("/work/x"), "", errAny},
		{"open nothing", Prefix + "open ", "", errAny},
		{"open no space", Prefix + "open" + b64("/work/x"), "", errAny},
		{"bad base64", Prefix + "open !!!!", "", errAny},
		{"url base64", Prefix + "open " + base64.URLEncoding.EncodeToString([]byte("/work/x>?")), "", errAny},
		{"no padding", Prefix + "open " + base64.RawStdEncoding.EncodeToString([]byte("/work/x")), "", errAny},
		{"padding bits", Prefix + "open L3dvcmsveB==", "", errAny},
		{"trailing garbage", open("/work/x") + " x", "", errAny},
		{"empty id", open("/work/x") + " ", "", errAny},
		{"id too long", open("/work/x") + " " + strings.Repeat("9", MaxID+1), "", errAny},
		{"id and more", open("/work/x") + " 1 2", "", errAny},
		{"negative id", open("/work/x") + " -1", "", errAny},
		{"empty editor", open("/work/x") + " 1 ", "", errAny},
		{"editor upper", open("/work/x") + " 1 Zed", "", errAny},
		{"editor and more", open("/work/x") + " 1 zed x", "", errAny},
		{"editor too long", open("/work/x") + " 1 " + strings.Repeat("z", MaxEditor+1), "", errAny},
		{"editor without id", open("/work/x") + " zed", "", errAny},
		{"trailing data", open("/work/x") + "AAAA", "", errAny},
		{"trailing CR", open("/work/x") + "\r", "", errAny},
		{"inner newline", Prefix + "open L3dv\ncmsveA==", "", errAny},
		{"double space", Prefix + "open  " + b64("/work/x"), "", errAny},
		{"line too long", Prefix + "open " + strings.Repeat("A", MaxLine), "", errAny},

		{"empty path", open(""), "", errAny},
		{"relative", open("work/x"), "", errAny},
		{"dotdot", open("/work/../etc/passwd"), "", errAny},
		{"dot", open("/work/./x"), "", errAny},
		{"double slash", open("//work/x"), "", errAny},
		{"inner double slash", open("/work//x"), "", errAny},
		{"trailing slash", open("/work/"), "", errAny},
		{"NUL", open("/work/a\x00b"), "", errAny},
		{"newline", open("/work/a\nb"), "", errAny},
		{"CR", open("/work/a\rb"), "", errAny},
		{"ESC", open("/work/\x1b[31m"), "", errAny},
		{"DEL", open("/work/a\x7f"), "", errAny},
		{"C1", open("/work/a\u0085b"), "", errAny},
		{"invalid UTF-8", open("/work/\xff"), "", errAny},
		{"MaxPath+1", open(long + "a"), "", errAny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := Parse(tc.line)
			switch {
			case tc.err == nil && err != nil:
				t.Fatalf("error %v", err)
			case tc.err == ErrNoise && !errors.Is(err, ErrNoise):
				t.Fatalf("error %v, want ErrNoise", err)
			case tc.err == errAny && (err == nil || errors.Is(err, ErrNoise)):
				t.Fatalf("error %v, want a refusal", err)
			}
			if req.Path != tc.want {
				t.Fatalf("path %q, want %q", req.Path, tc.want)
			}
		})
	}
}

var errAny = errors.New("any error")

func TestParseForward(t *testing.T) {
	type fw = Fwd
	many := strings.Repeat("1 2000 ", MaxForwards)
	for _, tc := range []struct {
		line string
		want Request // ID set: a refusal answers it
		ok   bool
	}{
		{"forward 3000 8080 7", Request{Op: "forward", Fwds: []fw{{3000, 8080}}, ID: "7"}, true},
		{"forward 1 65535 7", Request{Op: "forward", Fwds: []fw{{1, 65535}}, ID: "7"}, true},
		{"forward 22 1024 7", Request{Op: "forward", Fwds: []fw{{22, 1024}}, ID: "7"}, true},
		// Several, docker's 5000:8080 4000:1234 9000.
		{"forward 8080 5000 1234 4000 9000 9000 7", Request{Op: "forward", Fwds: []fw{{8080, 5000}, {1234, 4000}, {9000, 9000}}, ID: "7"}, true},
		// One machine port to two host ports is fine.
		{"forward 8080 5000 8080 5001 7", Request{Op: "forward", Fwds: []fw{{8080, 5000}, {8080, 5001}}, ID: "7"}, true},
		{"unforward 8080 7", Request{Op: "unforward", Fwds: []fw{{0, 8080}}, ID: "7"}, true},
		{"unforward 5000 4000 7", Request{Op: "unforward", Fwds: []fw{{0, 5000}, {0, 4000}}, ID: "7"}, true},
		{"forwards 7", Request{Op: "forwards", ID: "7"}, true},
		{"copy 7", Request{Op: "copy", ID: "7"}, true},
		{"copy", Request{}, false},
		{"copy x", Request{}, false},
		{"copy 7 8", Request{}, false},
		{"copy -7", Request{}, false},

		{"forward 3000 1023 7", Request{Op: "forward", ID: "7"}, false},
		{"forward 3000 65536 7", Request{Op: "forward", ID: "7"}, false},
		{"forward 0 8080 7", Request{Op: "forward", ID: "7"}, false},
		{"forward 03000 8080 7", Request{Op: "forward", ID: "7"}, false},
		{"forward -1 8080 7", Request{Op: "forward", ID: "7"}, false},
		{"forward +3000 8080 7", Request{Op: "forward", ID: "7"}, false},
		// All or none: one bad pair refuses them all.
		{"forward 3000 8080 3000 80 7", Request{Op: "forward", ID: "7"}, false},
		{"forward 3000 8080 4000 8080 7", Request{Op: "forward", ID: "7"}, false},
		{"unforward 5000 5000 7", Request{Op: "unforward", ID: "7"}, false},
		{"unforward 5000 80 7", Request{Op: "unforward", ID: "7"}, false},
		{"forward " + many + "7", Request{Op: "forward", ID: "7"}, false}, // the same host port
		{"forward " + many + "1 2001 7", Request{}, false},                // too many
		{"forward 3000 8080 3000 7", Request{}, false},
		{"forward 3000 8080", Request{}, false},
		{"forward 3000 7", Request{}, false},
		{"forward 3000 8080 7 x", Request{}, false},
		{"forward  3000 8080 7", Request{}, false},
		{"forward 3000 8080 7 ", Request{}, false},
		{"forward 3000 8080 x", Request{}, false},
		{"forward", Request{}, false},
		{"unforward 7", Request{}, false},
		{"unforward 80 7", Request{Op: "unforward", ID: "7"}, false},
		{"forwards", Request{}, false},
		{"forwards 7 8", Request{}, false},
		{"forwards " + strings.Repeat("9", MaxID+1), Request{}, false},
	} {
		req, err := Parse(Prefix + tc.line)
		if (err == nil) != tc.ok || !reflect.DeepEqual(req, tc.want) {
			t.Errorf("%q: %+v, %v; want %+v, ok %v", tc.line, req, err, tc.want, tc.ok)
		}
	}
	// The error names each culprit.
	for line, want := range map[string]string{
		"forward 3000 80 0 8080 x 9000 7":      `"0" is not a port (1-65535); "x" is not a port (1-65535)`,
		"forward 3000 80 4000 443 5000 5001 7": "host port 80 is below 1024; give a higher one as HOSTPORT:3000; host port 443 is below 1024; give a higher one as HOSTPORT:4000",
		"forward 3000 5000 4000 5000 7":        "host port 5000 is given twice",
	} {
		if _, err := Parse(Prefix + line); err == nil || err.Error() != want {
			t.Errorf("%q: %v, want %q", line, err, want)
		}
	}
	if got := AnswerText("7", "a\nb\n"); got != Prefix+"done 7 ok "+b64("a\nb\n")+"\n" {
		t.Errorf("text: %q", got)
	}
}

// A refused path still gives the id, so vmchamp-open hears why; the answer
// is one line.
func TestParseIDAnswer(t *testing.T) {
	req, err := Parse(open("/work/../x") + " 12")
	if err == nil || req.ID != "12" || req.Path != "" {
		t.Errorf("refused: %+v, %v", req, err)
	}
	if req, _ := Parse(open("/work/x")); req.ID != "" {
		t.Errorf("no id: %+v", req)
	}
	if req, err := Parse(open("/work/x") + " 12 zed"); err != nil || req.Editor != "zed" || req.ID != "12" {
		t.Errorf("editor: %+v, %v", req, err)
	}
	if req, err := Parse(open("/work/x") + " 12 Zed"); err == nil || req.ID != "12" {
		t.Errorf("bad editor, answered: %+v, %v", req, err)
	}
	if got := Choose("12", []string{"zed", "vscode"}); got != Prefix+"done 12 choose zed vscode\n" {
		t.Errorf("choose: %q", got)
	}
	if got := Answer("12", nil); got != Prefix+"done 12 ok\n" {
		t.Errorf("ok: %q", got)
	}
	got := Answer("12", errors.New("no editor\nat all"))
	if got != Prefix+"done 12 err "+b64("no editor\nat all")+"\n" || strings.Count(got, "\n") != 1 {
		t.Errorf("err: %q", got)
	}
}

// Any absolute, clean path of the machine, / too.
func TestCheckPath(t *testing.T) {
	for _, tc := range []struct {
		p  string
		ok bool
	}{
		{"/work/x", true},
		{"/", true},
		{"/etc/nginx/nginx.conf", true},
		{"etc", false},
		{"/etc/", false},
		{"/etc/../x", false},
		{"", false},
	} {
		if err := CheckPath(tc.p); (err == nil) != tc.ok {
			t.Errorf("CheckPath(%q) = %v, want ok %v", tc.p, err, tc.ok)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{
		Prefix + "ready 0f1e2d3c-4b5a-6978-8796-a5b4c3d2e1f0", open("/work/x"), open("/work/../x"), open("/work\x00"),
		Prefix + "open L3dvcmsveB==", "noise", Prefix, open("/home/u/é"),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, line string) {
		req, err := Parse(line)
		if err != nil {
			if req.Path != "" || req.ID != "" && !validID(req.ID) {
				t.Fatalf("error %v with request %+v", err, req)
			}
			return
		}
		if req.Op == "ready" || req.Op == "rebooted" {
			if line != Prefix+req.Op+" "+req.Boot || !ValidBoot(req.Boot) {
				t.Fatalf("%q accepted as %+v", line, req)
			}
			return
		}
		if req.Boot != "" {
			t.Fatalf("%q: boot %q in %+v", line, req.Boot, req)
		}
		if err := CheckPath(req.Path); err != nil {
			t.Fatalf("Parse accepted %q, CheckPath refuses it: %v", req.Path, err)
		}
		argv, err := Zed.Args("/usr/bin/zed", "m", req.Path)
		if err != nil {
			t.Fatal(err)
		}
		checkURL(t, argv[1], "m", req.Path)
		for _, e := range []Editor{VSCode, Cursor, JetBrains} {
			if _, err := e.Args("/usr/bin/x", "m", req.Path); err != nil {
				t.Fatalf("%s: %v", e.Name, err)
			}
		}
	})
}

// checkURL checks that arg is an ssh URL of alias whose path, decoded
// once as Zed does, is p.
func checkURL(t *testing.T, arg, alias, p string) {
	t.Helper()
	if strings.HasPrefix(arg, "-") {
		t.Fatalf("%q starts with -", arg)
	}
	u, err := url.Parse(arg)
	if err != nil {
		t.Fatalf("%q: %v", arg, err)
	}
	if u.Scheme != "ssh" || u.Host != alias || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		t.Fatalf("%q parses as %#v", arg, u)
	}
	if u.Path != p {
		t.Fatalf("%q has path %q, want %q", arg, u.Path, p)
	}
}

func TestZedArgs(t *testing.T) {
	for _, tc := range []struct{ path, url string }{
		{"/work", "ssh://m/work"},
		{"/", "ssh://m/"},
		{"/work/a b", "ssh://m/work/a%20b"},
		{"/tmp/a b#c?d%e;f,g:h/é.txt", "ssh://m/tmp/a%20b%23c%3Fd%25e%3Bf%2Cg%3Ah/%C3%A9.txt"},
		{"/work/%41", "ssh://m/work/%2541"},
		{"/work/-x", "ssh://m/work/-x"},
		{"/work/a+b=c&d@e", "ssh://m/work/a%2Bb%3Dc%26d%40e"},
		{"/work/~/.._x", "ssh://m/work/~/.._x"},
	} {
		argv, err := Zed.Args("/usr/bin/zed", "m", tc.path)
		if err != nil {
			t.Fatalf("%q: %v", tc.path, err)
		}
		if len(argv) != 2 || argv[0] != "/usr/bin/zed" || argv[1] != tc.url {
			t.Errorf("%q: argv %q, want [/usr/bin/zed %s]", tc.path, argv, tc.url)
		}
		checkURL(t, argv[1], "m", tc.path)
	}
	argv, err := Zed.Args("/usr/bin/zed", "my-proj_1.x", "/work")
	if err != nil || argv[1] != "ssh://my-proj_1.x/work" {
		t.Errorf("alias: %q, %v", argv, err)
	}
	for _, tc := range []struct{ editor, alias, path string }{
		{"zed", "m", "/work"},
		{"", "m", "/work"},
		{"/usr/bin/zed", "", "/work"},
		{"/usr/bin/zed", "-oProxyCommand=x", "/work"},
		{"/usr/bin/zed", "a b", "/work"},
		{"/usr/bin/zed", "a/b", "/work"},
		{"/usr/bin/zed", "u@m", "/work"},
		{"/usr/bin/zed", "m:22", "/work"},
		{"/usr/bin/zed", "m", "work"},
		{"/usr/bin/zed", "m", ""},
	} {
		if argv, err := Zed.Args(tc.editor, tc.alias, tc.path); err == nil {
			t.Errorf("Zed.Args(%q, %q, %q) = %q, want an error", tc.editor, tc.alias, tc.path, argv)
		}
	}
}

func TestOtherEditorArgs(t *testing.T) {
	for _, e := range []Editor{VSCode, Cursor} {
		argv, err := e.Args("/usr/bin/code", "m", "/work/a b")
		if err != nil || strings.Join(argv, "|") != "/usr/bin/code|--remote|ssh-remote+m|/work/a b" {
			t.Errorf("%s: %q, %v", e.Name, argv, err)
		}
	}
	argv, err := JetBrains.Args("/usr/bin/xdg-open", "m", "/work/a b&c#d")
	if err != nil || len(argv) != 2 || argv[0] != "/usr/bin/xdg-open" {
		t.Fatalf("jetbrains: %q, %v", argv, err)
	}
	u, err := url.Parse(argv[1])
	if err != nil || u.Scheme != "jetbrains" || u.Host != "gateway" || u.Path != "/ssh/environment" {
		t.Fatalf("jetbrains URL %q: %v", argv[1], err)
	}
	if q := u.Query(); q.Get("h") != "m" || q.Get("projectHint") != "/work/a b&c#d" || q.Get("launchIde") != "true" || len(q) != 3 {
		t.Errorf("jetbrains query %v", q)
	}
	for _, e := range Editors {
		if _, err := e.Args("/usr/bin/x", "-oProxyCommand=x", "/work"); err == nil {
			t.Errorf("%s takes an alias starting with -", e.Name)
		}
	}
}

// hostOnMac makes the host a Mac (on) for the test, without its own
// Homebrew and apps.
func hostOnMac(t *testing.T, on bool, bins, apps []string) {
	t.Helper()
	oldMac, oldBins, oldApps := onMac, macBinDirs, macAppDirs
	t.Cleanup(func() { onMac, macBinDirs, macAppDirs = oldMac, oldBins, oldApps })
	onMac, macBinDirs, macAppDirs = on, bins, apps
}

// putProgram puts an executable file at path.
func putProgram(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// VSCodium stands in for VS Code, which wins when both are there, with the
// same command line.
func TestVSCodium(t *testing.T) {
	hostOnMac(t, false, nil, nil)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	if _, _, err := FindEditor("vscode"); err == nil || !strings.Contains(err.Error(), "code or codium on PATH (a shell alias does not count)") {
		t.Errorf("none: %v", err)
	}
	codium := putProgram(t, bin+"/codium")
	e, p, err := FindEditor("")
	if err != nil || e.Name != "vscode" || p != codium {
		t.Fatalf("codium only: %s %s %v", e.Name, p, err)
	}
	if argv, err := e.Args(p, "m", "/work"); err != nil || strings.Join(argv, "|") != codium+"|--remote|ssh-remote+m|/work" {
		t.Errorf("argv %q %v", argv, err)
	}
	code := putProgram(t, bin+"/code")
	if _, p, err := FindEditor("vscode"); err != nil || p != code {
		t.Errorf("both: %s %v", p, err)
	}
}

// On a Mac an editor is found in Homebrew's dirs and in its app bundle,
// in /Applications or the home's, without a shell command on PATH.
func TestFindEditorMac(t *testing.T) {
	bin, brew, apps, home := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	hostOnMac(t, true, []string{brew}, []string{apps, "~/Applications"})
	t.Setenv("PATH", bin)
	t.Setenv("HOME", home)
	for _, e := range Editors {
		if _, _, err := FindEditor(e.Name); err == nil || !strings.Contains(err.Error(), ".app in the Applications folder") {
			t.Errorf("%s, not there: %v", e.Name, err)
		}
	}
	want := func(name, path string) {
		t.Helper()
		if _, p, err := FindEditor(name); err != nil || p != path {
			t.Errorf("%s: %s %v, want %s", name, p, err, path)
		}
	}
	want("vscode", putProgram(t, home+"/Applications/VSCodium.app/Contents/Resources/app/bin/codium"))
	want("vscode", putProgram(t, brew+"/codium"))
	want("vscode", putProgram(t, apps+"/Visual Studio Code.app/Contents/Resources/app/bin/code"))
	want("vscode", putProgram(t, bin+"/code"))
	want("cursor", putProgram(t, apps+"/Cursor.app/Contents/Resources/app/bin/cursor"))
	want("zed", putProgram(t, apps+"/Zed.app/Contents/MacOS/cli"))
	open := putProgram(t, bin+"/open")
	if _, _, err := FindEditor("jetbrains"); err == nil {
		t.Error("jetbrains without the Toolbox")
	}
	if err := os.MkdirAll(apps+"/JetBrains Toolbox.app", 0o755); err != nil {
		t.Fatal(err)
	}
	want("jetbrains", open)
}

// FindEditor takes the first editor on the host, or the one named.
func TestFindEditor(t *testing.T) {
	hostOnMac(t, false, nil, nil)
	bin, home := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", home)
	exe := func(dir, name string) string {
		p := dir + "/" + name
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	find := func(name string) (string, string, error) {
		e, prog, err := FindEditor(name)
		return e.Name, prog, err
	}
	if _, _, err := find(""); err == nil || !strings.Contains(err.Error(), EditorEnv) {
		t.Errorf("none: %v", err)
	}
	code := exe(bin, "code")
	if n, p, err := find(""); n != "vscode" || p != code || err != nil {
		t.Errorf("code only: %s %s %v", n, p, err)
	}
	zed := exe(home+"/.local/bin", "zed")
	if n, p, err := find(""); n != "zed" || p != zed || err != nil {
		t.Errorf("zed first: %s %s %v", n, p, err)
	}
	if n, _, err := find("vscode"); n != "vscode" || err != nil {
		t.Errorf("named: %s %v", n, err)
	}
	if _, _, err := find("cursor"); err == nil || !strings.Contains(err.Error(), EditorEnv+"=cursor") {
		t.Errorf("named, missing: %v", err)
	}
	if _, _, err := find("emacs"); err == nil || !strings.Contains(err.Error(), "jetbrains") {
		t.Errorf("unknown: %v", err)
	}
	exe(home+"/.local/share/JetBrains/Toolbox/bin", "jetbrains-toolbox")
	if _, _, err := find("jetbrains"); err == nil {
		t.Error("jetbrains without xdg-open")
	}
	open := exe(bin, "xdg-open")
	if n, p, err := find("jetbrains"); n != "jetbrains" || p != open || err != nil {
		t.Errorf("jetbrains: %s %s %v", n, p, err)
	}
}

// Pick: the request's editor, else the host's choice; Ask offers the
// editors on the host unless EditorEnv is set or there is only one.
func TestPick(t *testing.T) {
	hostOnMac(t, false, nil, nil)
	bin := t.TempDir()
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
	exe := func(name string) {
		if err := os.WriteFile(bin+"/"+name, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	pick := func(env, want string) string {
		e, _, choices, err := Pick(env, want)
		if err != nil {
			return "err " + err.Error()
		}
		if choices != nil {
			return "choose " + strings.Join(choices, " ")
		}
		return e.Name
	}
	check := func(cases [][3]string) {
		t.Helper()
		for _, c := range cases {
			got := pick(c[0], c[1])
			// Errors by their start, choices whole.
			if !strings.HasPrefix(got, c[2]) || strings.HasPrefix(got, "choose") && got != c[2] {
				t.Errorf("Pick(%q, %q) = %q, want %q…", c[0], c[1], got, c[2])
			}
		}
	}
	check([][3]string{
		{"", Ask, "err no editor on the host"},
		{"", Menu, "err no editor on the host"},
		{"", "zed", "err no zed on the host"},
	})
	exe("code")
	check([][3]string{{"", Ask, "vscode"}, {"", Menu, "vscode"}})
	exe("cursor")
	check([][3]string{
		// Not on the host: after the others, marked.
		{"", Menu, "choose vscode cursor -zed -jetbrains"},
		{"", Ask, "choose vscode cursor"},
	})
	exe("zed")
	check([][3]string{
		{"", Ask, "choose zed vscode cursor"},
		{"cursor", Ask, "cursor"},
		{"cursor", Menu, "cursor"},
		{"", "", "zed"},
		{"cursor", "", "cursor"},
		{"cursor", "vscode", "vscode"},
		{"", "jetbrains", "err no jetbrains on the host"},
		{"", "emacs", "err unknown editor emacs; known: "},
	})
}

// vmchamp-confirm's request: the code (base64, at most MaxConfirmIn
// bytes) and an id; anything else is refused.
func TestParseConfirm(t *testing.T) {
	r, err := Parse(Prefix + "confirm " + b64("cloud-fox") + " 42")
	if err != nil || r.Op != "confirm" || r.Text != "cloud-fox" || r.ID != "42" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{
		Prefix + "confirm " + b64("cloud-fox"),
		Prefix + "confirm " + b64(strings.Repeat("a", MaxConfirmIn+1)) + " 1",
		Prefix + "confirm !!! 1",
		Prefix + "confirm " + b64("x") + " 1 2",
	} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
}
