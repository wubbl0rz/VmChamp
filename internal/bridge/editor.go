package bridge

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// EditorEnv names the editor vmchamp-open opens in; unset, it is the first
// of Editors that is on the host.
const EditorEnv = "VMCHAMP_EDITOR"

// Editor is one editor vmchamp-open can open in.
type Editor struct {
	Name string // as EditorEnv and requests name it
	// Command is the command in the machine that opens in this editor,
	// a symlink to vmchamp-open.
	Command string
	// Needs is what it takes, for an error: the programs looked for, where.
	// MacNeeds is Needs on a Mac, "" for the same.
	Needs, MacNeeds string
	// find returns the program to run, an absolute path.
	find func() (string, error)
	// argv opens path of the ssh host alias with prog (from find); Args
	// has checked all three.
	argv func(prog, alias, path string) []string
}

// Args is the argv that opens path of the ssh host alias with prog (from
// FindEditor): never through a shell. prog must be absolute, so that no
// PATH lookup happens; alias a plain ssh alias ([A-Za-z0-9._-]+, not
// starting with '-': editors hand it to ssh); path absolute (Parse has
// checked it further). Every editor finds the alias in ~/.ssh/config,
// through vmchamp's Include.
func (e Editor) Args(prog, alias, path string) ([]string, error) {
	if !filepath.IsAbs(prog) {
		return nil, fmt.Errorf("editor %q is not an absolute path", prog)
	}
	if !plainAlias(alias) {
		return nil, fmt.Errorf("%q is not a plain ssh alias", alias)
	}
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("path %q is not absolute", path)
	}
	return e.argv(prog, alias, path), nil
}

// Editors are the editors vmchamp-open knows, in the order FindEditor tries
// them without EditorEnv.
var Editors = []Editor{Zed, VSCode, Cursor, JetBrains}

// Zed opens an ssh:// URL (zed-industries/zed, crates/cli/src/main.rs and
// crates/zed/src/zed/open_listener.rs): the CLI passes it on unchanged,
// without path:line:col parsing, and Zed opens url.path() percent-decoded
// once, without query ('?') or fragment ('#'). So every byte of path but
// '/' and the unreserved A-Za-z0-9-._~ is percent-encoded and arrives as
// it was. Starting with "ssh://", it is never taken for an option.
var Zed = Editor{
	Name: "zed", Command: "vmchamp-zed",
	Needs:    "zed or zeditor (Arch and others) on PATH, or ~/.local/bin/zed",
	MacNeeds: "Zed.app in " + macAppsText + ", or zed on PATH",
	// Zed's install script puts it in ~/.local/bin, not always on the PATH
	// of whatever started vmchamp.
	find: program{names: []string{"zed", "zeditor"}, home: ".local/bin/zed", app: "Zed.app/Contents/MacOS/cli"}.find,
	argv: func(prog, alias, path string) []string { return []string{prog, "ssh://" + alias + escapePath(path)} },
}

// VSCode opens a folder or file of an ssh host with Microsoft's Remote -
// SSH extension: --remote ssh-remote+<alias> <path>. The path is an
// argument of its own, absolute, so it never starts with '-'.
//
// Without VS Code it is VSCodium, the same program with the same command
// line; its extension Open Remote - SSH (jeanp413.open-remote-ssh)
// resolves the same ssh-remote+<alias>.
var VSCode = Editor{
	Name: "vscode", Command: "vmchamp-code",
	Needs:    "code or codium on PATH (a shell alias does not count), with the extension Remote - SSH (VSCodium: Open Remote - SSH)",
	MacNeeds: "Visual Studio Code.app or VSCodium.app in " + macAppsText + ", or code or codium on PATH (a shell alias does not count), with the extension Remote - SSH (VSCodium: Open Remote - SSH)",
	find: func() (string, error) {
		if p, err := (program{names: []string{"code"}, app: "Visual Studio Code.app/Contents/Resources/app/bin/code"}).find(); err == nil {
			return p, nil
		}
		return program{names: []string{"codium"}, app: "VSCodium.app/Contents/Resources/app/bin/codium"}.find()
	},
	argv: remoteSSH,
}

// Cursor is VS Code's fork, with the same command line.
var Cursor = Editor{
	Name: "cursor", Command: "vmchamp-cursor",
	Needs:    "cursor on PATH",
	MacNeeds: "Cursor.app in " + macAppsText + ", or cursor on PATH",
	find:     program{names: []string{"cursor"}, app: "Cursor.app/Contents/Resources/app/bin/cursor"}.find,
	argv:     remoteSSH,
}

func remoteSSH(prog, alias, path string) []string {
	return []string{prog, "--remote", "ssh-remote+" + alias, path}
}

// JetBrains hands the machine to the Toolbox App, which runs the remote
// IDE in it and opens the project, through its universal link
// (jetbrains.com/help/toolbox-app/gettings-started-with-ssh.html), opened
// with xdg-open (open on a Mac). h is the alias, so the Toolbox takes user, port and key
// from ~/.ssh/config.
//
// shortcut: no ideHint, the Toolbox asks which IDE; and not tried against
// a real Toolbox yet. Add a hint once vmchamp knows the project's IDE.
var JetBrains = Editor{
	Name: "jetbrains", Command: "vmchamp-jetbrains",
	Needs:    "the JetBrains Toolbox App (jetbrains-toolbox on PATH or in ~/.local/share/JetBrains/Toolbox/bin) and xdg-open",
	MacNeeds: "JetBrains Toolbox.app in " + macAppsText,
	find: func() (string, error) {
		if onMac {
			if !macApp("JetBrains Toolbox.app") {
				return "", errors.New("not found")
			}
			return program{names: []string{"open"}}.find()
		}
		if _, err := (program{names: []string{"jetbrains-toolbox"}, home: ".local/share/JetBrains/Toolbox/bin/jetbrains-toolbox"}).find(); err != nil {
			return "", err
		}
		return program{names: []string{"xdg-open"}}.find()
	},
	argv: func(prog, alias, path string) []string {
		q := url.Values{"h": {alias}, "launchIde": {"true"}, "projectHint": {path}}
		return []string{prog, "jetbrains://gateway/ssh/environment?" + q.Encode()}
	},
}

// Ask, as a request's editor, asks the host which editors to offer: the
// vmchamp-open of older images sends it.
const Ask = "ask"

// Menu is Ask, but the choices are all of Editors, those not on the host
// after the others and marked with a leading NotFound.
const Menu = "menu"

// NotFound marks a choice of Menu that is not on the host.
const NotFound = "-"

// Pick is the editor a request wants opened in, and the program to run
// for it. env is EditorEnv on the host. want is the request's editor:
//   - "": env's, else the first of Editors on the host;
//   - an Editors name: that one;
//   - Ask or Menu: env's if set, else the editors on the host: one is
//     taken, the names of several are returned to choose from (no
//     Editor then); with Menu also those not on the host (NotFound).
func Pick(env, want string) (ed Editor, prog string, choices []string, err error) {
	switch {
	case (want == Ask || want == Menu) && env == "":
		var found []Editor
		var progs, missing []string
		for _, e := range Editors {
			if p, err := e.find(); err == nil {
				found, progs = append(found, e), append(progs, p)
				choices = append(choices, e.Name)
			} else {
				missing = append(missing, NotFound+e.Name)
			}
		}
		if len(found) == 1 {
			return found[0], progs[0], nil, nil
		}
		if len(found) > 1 {
			if want == Menu {
				choices = append(choices, missing...)
			}
			return Editor{}, "", choices, nil
		}
		ed, prog, err = FindEditor("")
		return ed, prog, nil, err
	case want == Ask || want == Menu || want == "":
		ed, prog, err = FindEditor(env)
		return ed, prog, nil, err
	}
	e, ok := editorNamed(want)
	if !ok {
		return Editor{}, "", nil, fmt.Errorf("unknown editor %s; known: %s", want, editorNames())
	}
	if prog, err = e.find(); err != nil {
		return Editor{}, "", nil, fmt.Errorf("no %s on the host: it needs %s", want, e.needs())
	}
	return e, prog, nil, nil
}

// FindEditor finds the editor name names (EditorEnv), or with "" the
// first of Editors on the host, and the program to run for it.
func FindEditor(name string) (Editor, string, error) {
	if name != "" {
		e, ok := editorNamed(name)
		if !ok {
			return Editor{}, "", fmt.Errorf("%s=%s: unknown editor; known: %s", EditorEnv, name, editorNames())
		}
		prog, err := e.find()
		if err != nil {
			return Editor{}, "", fmt.Errorf("%s=%s, but the host has no %s: it needs %s", EditorEnv, name, name, e.needs())
		}
		return e, prog, nil
	}
	for _, e := range Editors {
		if prog, err := e.find(); err == nil {
			return e, prog, nil
		}
	}
	return Editor{}, "", fmt.Errorf("no editor on the host: install one of %s, or set %s", editorNames(), EditorEnv)
}

func editorNamed(name string) (Editor, bool) {
	for _, e := range Editors {
		if e.Name == name {
			return e, true
		}
	}
	return Editor{}, false
}

func editorNames() string {
	var names []string
	for _, e := range Editors {
		names = append(names, e.Name)
	}
	return strings.Join(names, ", ")
}

// macAppsText is macAppDirs for an error: in words, as the machine sees
// no paths of the host.
const macAppsText = "the Applications folder"

// The Mac's part of program.find, vars for tests: whether this is one, and
// where programs are that the PATH of whatever started vmchamp may lack
// (Homebrew's, on Apple Silicon and Intel) and apps ("~": the home).
var (
	onMac      = runtime.GOOS == "darwin"
	macBinDirs = []string{"/opt/homebrew/bin", "/usr/local/bin"}
	macAppDirs = []string{"/Applications", "~/Applications"}
)

func (e Editor) needs() string {
	if onMac && e.MacNeeds != "" {
		return e.MacNeeds
	}
	return e.Needs
}

// program is a program of the host and where to look for it.
type program struct {
	names []string // on PATH, the first there wins
	home  string   // a path under the home, "" for none
	// app is the program inside its app bundle on a Mac, below macAppDirs:
	// there too when the app's "install the shell command" was not run.
	app string
}

// find finds p on PATH, else under the home, else on a Mac in macBinDirs
// and its app bundle: an executable file, absolute.
func (p program) find() (string, error) {
	var paths []string
	if p.home != "" {
		paths = append(paths, "~/"+p.home)
	}
	if onMac {
		for _, d := range macBinDirs {
			for _, name := range p.names {
				paths = append(paths, d+"/"+name)
			}
		}
		if p.app != "" {
			for _, d := range macAppDirs {
				paths = append(paths, d+"/"+p.app)
			}
		}
	}
	return findProgram(p.names, paths...)
}

// macApp tells whether the app bundle name is in one of macAppDirs.
func macApp(name string) bool {
	home, herr := os.UserHomeDir()
	for _, d := range macAppDirs {
		if rel, ok := strings.CutPrefix(d, "~/"); ok {
			if herr != nil {
				continue
			}
			d = filepath.Join(home, rel)
		}
		if fi, err := os.Stat(filepath.Join(d, name)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}

// findProgram finds the first of names on PATH, else the first of paths
// ("~/…" under the home) that is an executable file; absolute.
func findProgram(names []string, paths ...string) (string, error) {
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			if p, err = filepath.Abs(p); err == nil {
				return p, nil
			}
		}
	}
	home, herr := os.UserHomeDir()
	for _, p := range paths {
		if rel, ok := strings.CutPrefix(p, "~/"); ok {
			if herr != nil {
				continue
			}
			p = filepath.Join(home, rel)
		}
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p, nil
		}
	}
	return "", errors.New("not found")
}

func plainAlias(a string) bool {
	if a == "" || a[0] == '-' {
		return false
	}
	for i := 0; i < len(a); i++ {
		c := a[i]
		if !('A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

// escapePath percent-encodes p for the path of a URL, see Zed.
func escapePath(p string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		c := p[i]
		if 'A' <= c && c <= 'Z' || 'a' <= c && c <= 'z' || '0' <= c && c <= '9' ||
			c == '-' || c == '.' || c == '_' || c == '~' || c == '/' {
			b.WriteByte(c)
			continue
		}
		b.WriteByte('%')
		b.WriteByte(hex[c>>4])
		b.WriteByte(hex[c&15])
	}
	return b.String()
}
