package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// helpUpdate writes the golden files and docs/help anew instead of
// comparing (go generate ./cmd/vmchamp).
var helpUpdate = os.Getenv("VMCHAMP_HELP_UPDATE") == "1"

// golden compares got with the file path, or writes it with helpUpdate.
func golden(t *testing.T, path, got string) {
	if strings.HasPrefix(path, helpDocs) && !helpUpdate && noHelpDocs() {
		return
	}
	t.Helper()
	if helpUpdate {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (go generate ./cmd/vmchamp writes it)", err)
	}
	if string(want) != got {
		t.Errorf("%s is stale (go generate ./cmd/vmchamp). Got:\n%s", path, got)
	}
}

// helpDocs is where the full pages are generated to.
var helpDocs = filepath.Join("..", "..", "docs", "help")

// noHelpDocs: docs/help is not there (a tree without the generated
// pages); then they are not checked.
func noHelpDocs() bool {
	_, err := os.Stat(helpDocs)
	return os.IsNotExist(err)
}

// docFile is the file of command name's full page in helpDocs.
func docFile(name string) string {
	return filepath.Join(helpDocs, name+".md")
}

// docLink is the link to page name in helpDocs: its command's file, at
// the section of a subcommand.
func docLink(name string) string {
	link := filepath.Base(docFile(commandPage(name)))
	if parentPage(name) != "" {
		link += "#vmchamp-" + strings.ReplaceAll(name, " ", "-")
	}
	return link
}

// pageOptions are the options the page out lists, by their long name,
// without --help.
func pageOptions(out string) []string {
	_, opts, _ := strings.Cut(out, "\nOptions:\n")
	opts, _, _ = strings.Cut(opts, "\n\n")
	var names []string
	for _, m := range regexp.MustCompile(`(?m)^  (?:-[a-z], )?--([a-z][a-z0-9-]*)`).FindAllStringSubmatch(opts, -1) {
		if m[1] != "help" {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return names
}

// realOptions are the options of fl by their long names, sorted.
func realOptions(fl *flag.FlagSet) []string {
	var names []string
	fl.VisitAll(func(f *flag.Flag) {
		if f.Usage != "" {
			names = append(names, f.Name)
		}
	})
	slices.Sort(names)
	return names
}

// Every command and subcommand has its short page (X --help): at most
// 25 lines of at most 80 columns, with Usage, Options, Examples and
// More: vmchamp help X; the options the command takes. A command has
// its full page (vmchamp help X): the short one's content, then the
// details; generated into docs/help/X.md. A subcommand's full page is
// a section of its command's: vmchamp help X Y prints it from there on,
// starting with its title and its short page's content.
func TestHelpPages(t *testing.T) {
	names := pageNames()
	for name := range pages {
		if !slices.Contains(names, name) {
			t.Errorf("page %s is not in its parent's Commands", name)
		}
	}
	for _, name := range names {
		words := strings.Fields(name)
		out, stderr, code := runMain(t, append(slices.Clone(words), "--help")...)
		if code != 0 {
			t.Fatalf("%s --help: exit %d %s", name, code, stderr)
		}
		if n := strings.Count(out, "\n"); n > 25 {
			t.Errorf("%s --help: %d lines, at most 25", name, n)
		}
		for _, l := range strings.Split(out, "\n") {
			if len([]rune(l)) > 80 {
				t.Errorf("%s --help: line over 80: %q", name, l)
			}
		}
		// An example may pipe vmchamp into the shell (completion).
		for _, s := range []string{"Usage: vmchamp " + name, "\nOptions:\n", "\nExamples:\n  ", "\n  vmchamp "} {
			if !strings.Contains(out, s) {
				t.Errorf("%s --help: no %q", name, s)
			}
		}
		more := "\nMore: vmchamp help " + name + "\n"
		if !strings.HasSuffix(out, more) {
			t.Errorf("%s --help does not end with %q:\n%s", name, more, out)
		}
		if strings.Contains(strings.ToLower(out), "human") {
			t.Errorf("%s --help says human", name)
		}
		// --help between the words gives the same page.
		if len(words) > 1 {
			mixed := append([]string{words[0], "--help"}, words[1:]...)
			if got, _, _ := runMain(t, mixed...); got != out {
				t.Errorf("%q: not the page of %s", mixed, name)
			}
		}

		// The full page: the short one's content first; a
		// subcommand's from its section in its command's.
		head := strings.TrimSuffix(out, more) + "\n"
		full, stderr, code := runMain(t, append([]string{"help"}, words...)...)
		if code != 0 {
			t.Fatalf("help %s: exit %d %s", name, code, stderr)
		}
		start := head
		if parentPage(name) != "" {
			start = "vmchamp " + name + "\n" + head
			if cmdFull, _, _ := runMain(t, "help", words[0]); !strings.HasSuffix(cmdFull, "\n"+full) {
				t.Errorf("help %s is not the end of help %s", name, words[0])
			}
		}
		if !strings.HasPrefix(full, start) || len(full) <= len(start) {
			t.Errorf("help %s does not start with %q:\n%s", name, start, full)
		}
		if !strings.HasSuffix(full, "\nMore: vmchamp help\n") {
			t.Errorf("help %s: no More at its end", name)
		}
		if strings.Contains(full, "{{") || strings.Contains(full, "\n# ") || strings.Contains(full, "\n## ") {
			t.Errorf("help %s: a placeholder or heading mark left", name)
		}
		if parentPage(name) == "" {
			golden(t, docFile(name), helpMarkdown(name, head))
		}

		// The options: those the command takes.
		got := pageOptions(out)
		var want []string
		switch {
		case words[0] == "filter":
			sub, gsub := "", ""
			if len(words) > 1 {
				sub = words[1]
			}
			if len(words) > 2 {
				gsub = words[2]
			}
			want = slices.Sorted(slices.Values(filterFlagNames(sub, gsub)))
		case len(words) == 1 && name != "features" && name != "self" && name != "unattended":
			want = realOptions(commandFlags(name))
		default:
			// A subcommand's: some of its command's.
			for _, o := range got {
				if commandFlags(words[0]).Lookup(o) == nil && words[0] != "unattended" {
					t.Errorf("%s --help lists --%s, %s takes none", name, o, words[0])
				}
			}
			continue
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s --help lists the options %q, it takes %q", name, got, want)
		}
	}
	// Each subcommand of filter and filter groups has its page.
	for _, s := range filterSubs {
		if !slices.Contains(names, "filter "+s) {
			t.Errorf("filter %s has no page", s)
		}
	}
	for _, s := range groupsSubs {
		if !slices.Contains(names, "filter groups "+s) {
			t.Errorf("filter groups %s has no page", s)
		}
	}
	for _, s := range featuresCommands {
		if !slices.Contains(names, "features "+s) {
			t.Errorf("features %s has no page", s)
		}
	}
	for _, s := range subcommandNames(selfCmds) {
		if !slices.Contains(names, "self "+s) {
			t.Errorf("self %s has no page", s)
		}
	}
}

// The sources of the details: one per command, starting with a
// heading, then a section "# Y" per subcommand Y (as many words as it
// has), in the order of the pages and after the command's own, with
// "## " headings only in those; within 72 columns, without the word
// human.
func TestHelpText(t *testing.T) {
	names := pageNames()
	files, err := fs.Glob(helpFiles, "helptext/*.txt")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if !slices.ContainsFunc(allDocs(), func(d doc) bool { return helpFile(d.name) == f }) {
			t.Errorf("%s is of no command", f)
		}
		src, _ := helpFiles.ReadFile(f)
		if !strings.HasPrefix(string(src), "# ") {
			t.Errorf("%s does not start with a heading", f)
		}
		for i, l := range strings.Split(string(src), "\n") {
			if len([]rune(l)) > 72 {
				t.Errorf("%s:%d: over 72 columns", f, i+1)
			}
		}
		if strings.Contains(strings.ToLower(string(src)), "human") {
			t.Errorf("%s says human", f)
		}
	}
	for _, d := range allDocs() {
		if _, err := helpFiles.ReadFile(helpFile(d.name)); err != nil {
			t.Errorf("command %s has no %s", d.name, helpFile(d.name))
			continue
		}
		var want, got []string
		for _, n := range names {
			if parentPage(n) != "" && commandPage(n) == d.name {
				want = append(want, strings.TrimPrefix(n, d.name+" "))
			}
		}
		for _, s := range helpSections(d.name) {
			if _, ok := pages[d.name+" "+s.head]; ok {
				got = append(got, s.head)
				continue
			}
			if len(got) > 0 {
				t.Errorf("%s: section %q after a subcommand's", helpFile(d.name), s.head)
			}
			if strings.HasPrefix(s.body, "## ") || strings.Contains(s.body, "\n## ") {
				t.Errorf("%s: a ## heading in %q, not a subcommand's", helpFile(d.name), s.head)
			}
		}
		if !slices.Equal(got, want) {
			t.Errorf("%s: the sections of the subcommands are %q, want %q", helpFile(d.name), got, want)
		}
	}
}

// docs/help: the index, and no file but the commands'.
func TestHelpDocs(t *testing.T) {
	if noHelpDocs() && !helpUpdate {
		t.Skip("no docs/help here (go generate ./cmd/vmchamp makes it)")
	}
	var b strings.Builder
	b.WriteString("# vmchamp help\n\n")
	b.WriteString("<!-- Generated by go generate ./cmd/vmchamp: edit cmd/vmchamp/helppages.go and cmd/vmchamp/helptext/, not this file. -->\n\n")
	b.WriteString("The full page of each command, as `vmchamp help <command>` shows it,\n")
	b.WriteString("with a section per subcommand (`vmchamp help <command> <subcommand>`).\n")
	b.WriteString("`vmchamp <command> --help` shows the short page.\n\n")
	hidden := false
	for _, name := range pageNames() {
		depth := 0
		for p := parentPage(name); p != ""; p = parentPage(p) {
			depth++
		}
		summary := ""
		if d, ok := findDoc(name); ok {
			summary = d.summary
			if !hidden && slices.Contains(hiddenDocs, d) {
				hidden = true
				b.WriteString("\nNot in the overview nor in the shell completion:\n\n")
			}
		} else if p := parentPage(name); p != "" {
			pp := pages[p]
			summary = pp.descs[slices.Index(pp.cmds, strings.TrimPrefix(name, p+" "))]
		}
		fmt.Fprintf(&b, "%s- [vmchamp %s](%s): %s\n", strings.Repeat("  ", depth), name, docLink(name), summary)
	}
	golden(t, filepath.Join(helpDocs, "README.md"), b.String())
	entries, err := os.ReadDir(helpDocs)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() == "README.md" {
			continue
		}
		if !slices.ContainsFunc(allDocs(), func(d doc) bool { return filepath.Base(docFile(d.name)) == e.Name() }) {
			if helpUpdate {
				os.Remove(filepath.Join(helpDocs, e.Name()))
				continue
			}
			t.Errorf("docs/help/%s is of no command (go generate ./cmd/vmchamp removes it)", e.Name())
		}
	}
}

// The overview: its golden file; it explains [name | dir] and
// unattended once, and how to get a command's pages.
func TestHelpOverview(t *testing.T) {
	out, _, code := runMain(t, "help")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	golden(t, filepath.Join("testdata", "help", "overview.txt"), out)
	for _, h := range []string{"--help", "-h"} {
		if got, _, _ := runMain(t, h); got != out {
			t.Errorf("vmchamp %s differs from vmchamp help", h)
		}
	}
	// The version as --version says it, then the README's tagline; the
	// options vmchamp itself takes; VMCHAMP_DIR in one line.
	ver, _, _ := runMain(t, "--version")
	head := "VmChamp " + strings.TrimPrefix(strings.TrimSpace(ver), "vmchamp ") + " · " + tagline
	if got := strings.Join(strings.Fields(strings.SplitN(out, "\n\n", 2)[0]), " "); got != head {
		t.Errorf("overview starts with %q, want %q", got, head)
	}
	for _, s := range []string{"\nOptions:\n  -h, --help   this page\n  --version    print vmchamp's version\n",
		"\nEnvironment:\n  VMCHAMP_DIR  keep vmchamp's files in another directory (vmchamp help self)\n\nMore:"} {
		if !strings.Contains(out, s) {
			t.Errorf("overview lacks %q", s)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if n := len([]rune(l)); n > 80 {
			t.Errorf("overview: line of %d: %q", n, l)
		}
	}
	// help --help and help help are help's own pages, not the overview.
	short, _, code := runMain(t, "help", "--help")
	if code != 0 || !strings.HasPrefix(short, "Usage: vmchamp help ") || !strings.HasSuffix(short, "\nMore: vmchamp help help\n") {
		t.Errorf("help --help: exit %d\n%s", code, short)
	}
	full, _, code := runMain(t, "help", "help")
	if code != 0 || !strings.HasPrefix(full, strings.TrimSuffix(short, "More: vmchamp help help\n")) || !strings.Contains(full, "Two pages per command") {
		t.Errorf("help help: exit %d\n%s", code, full)
	}
	for _, s := range []string{"[name | dir] is a project", "vmchamp unattended <command> is for scripts and agents", "vmchamp help <command>"} {
		if strings.Count(out, s) != 1 {
			t.Errorf("overview: %q not once", s)
		}
	}
	if strings.Contains(out, "Topics") {
		t.Errorf("overview lists topics:\n%s", out)
	}
}

// help of something that is no page: an error, exit 2; so is an
// unknown command itself.
func TestHelpUnknown(t *testing.T) {
	for _, args := range [][]string{{"nope"}, {"filter", "nope"}, {"internal"}, {"internal", "bridge"}} {
		_, stderr, code := runMain(t, append([]string{"help"}, args...)...)
		if code != 2 || !strings.Contains(stderr, "unknown command") {
			t.Errorf("help %q: exit %d %s", args, code, stderr)
		}
	}
	if _, stderr, code := runMain(t, "nope"); code != 2 || !strings.Contains(stderr, `unknown command "nope"`) {
		t.Errorf("nope: exit %d %s", code, stderr)
	}
	// Other names of commands work there too.
	if out, _, code := runMain(t, "help", "ps"); code != 0 || !strings.HasPrefix(out, "Usage: vmchamp ls") {
		t.Errorf("help ps: exit %d\n%s", code, out)
	}
}

// helpRunnable are the pages whose examples TestHelpExamples runs:
// those that need no machine.
func helpRunnable(name string) bool {
	return strings.HasPrefix(name, "filter") || strings.HasPrefix(name, "config")
}

// The examples of the pages that need no machine work, in order, on a
// project of their own (an editor that changes nothing; --follow,
// which waits for Ctrl+C, only parsed).
func TestHelpExamples(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "proj")
	if err := os.MkdirAll(filepath.Join(home, "src", "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// A vmchamp project (filter groups wants one): its settings.
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	set, err := project.At(dir).SettingsFile()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(set), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(set, []byte("backend=container\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "VMCHAMP_TEST_MAIN=1", "HOME="+home, "VISUAL=true", "EDITOR=true",
		"XDG_CONFIG_HOME="+filepath.Join(home, ".config"), "XDG_CACHE_HOME="+filepath.Join(home, ".cache"),
		"XDG_DATA_HOME="+filepath.Join(home, ".local", "share"), "VMCHAMP_DIR=")
	for _, name := range pageNames() {
		if !helpRunnable(name) {
			continue
		}
		for _, ex := range pages[name].examples {
			words := shellWords(t, ex)
			for len(words) > 0 && strings.Contains(words[0], "=") {
				words = words[1:] // VISUAL=nano: the test's editor
			}
			if len(words) == 0 || words[0] != "vmchamp" || !strings.HasPrefix(strings.Join(words, " "), "vmchamp "+name) {
				t.Errorf("%s: example %q is not of the command", name, ex)
				continue
			}
			if slices.Contains(words, "--follow") {
				continue
			}
			for i, w := range words {
				if rest, ok := strings.CutPrefix(w, "~/"); ok {
					words[i] = filepath.Join(home, rest)
				}
			}
			cmd := exec.Command(os.Args[0], words[1:]...)
			cmd.Env, cmd.Dir = env, dir
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()
			code := 0
			var exit *exec.ExitError
			if errors.As(err, &exit) {
				code = exit.ExitCode()
			} else if err != nil {
				t.Fatal(err)
			}
			// filter test exits 1 for a target the rules deny.
			if code != 0 && !(len(words) > 2 && words[2] == "test" && code == 1) {
				t.Errorf("%s: exit %d:\n%s", ex, code, out.String())
			}
		}
	}
	// Every page has examples of vmchamp (completion's run it in a source line).
	for _, name := range pageNames() {
		p := pages[name]
		if len(p.examples) == 0 || !strings.Contains(p.examples[0], "vmchamp ") {
			t.Errorf("%s: no example, or the first is not of vmchamp", name)
		}
	}
}

// shellWords splits s as a shell does, for the quoting the examples use.
func shellWords(t *testing.T, s string) []string {
	t.Helper()
	var words []string
	for _, m := range regexp.MustCompile(`'[^']*'|"[^"]*"|\S+`).FindAllString(s, -1) {
		if len(m) >= 2 && (m[0] == '\'' || m[0] == '"') {
			m = m[1 : len(m)-1]
		}
		words = append(words, m)
	}
	return words
}

// vmchamp help X Y opens at Y's section: less (by its name, with
// arguments too) takes +Ng; elsewhere the page starts at that line.
func TestHelpAtSection(t *testing.T) {
	for pg, want := range map[string]bool{"less": true, "less -R": true, "/usr/bin/less -FRX": true, "more": false, "most": false, "lessfile": false} {
		t.Setenv("PAGER", pg)
		if got, less := pagerCommand(); got != pg || less != want {
			t.Errorf("PAGER=%q: %q, less %v", pg, got, less)
		}
	}
	text, line := fullPage("features", pages["features"], "test")
	if lines := strings.Split(text, "\n"); line < 2 || lines[line-1] != "vmchamp features test" {
		t.Fatalf("line %d is not the section of features test", line)
	}
	var b strings.Builder
	showPaged(&b, text, line)
	if !strings.HasPrefix(b.String(), "vmchamp features test\nUsage: vmchamp features test ") || !strings.HasSuffix(text, b.String()) {
		t.Errorf("not from the section on:\n%s", b.String())
	}
	if _, line := fullPage("features", pages["features"], ""); line != 0 {
		t.Errorf("without a subcommand: line %d", line)
	}
}
