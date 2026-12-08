package main

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// update writes the overview's golden file and the Usage blocks of
// guide/ again instead of comparing:
// go test ./cmd/vmchamp -run 'TestGuideUsage|TestHelpOverview' -update
var update = flag.Bool("update", false, "write the help goldens and the guide's Usage blocks")

// guideDir is the guide in the repo.
var guideDir = filepath.Join("..", "..", "guide")

// golden compares got with the file path, or writes it with -update.
func golden(t *testing.T, path, got string) {
	t.Helper()
	if *update {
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
		t.Fatalf("%v (-update writes it)", err)
	}
	if string(want) != got {
		t.Errorf("%s is stale (-update). Got:\n%s", path, got)
	}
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

// helpOut is the page vmchamp WORDS --help prints.
func helpOut(t *testing.T, name string) string {
	t.Helper()
	out, stderr, code := runMain(t, append(strings.Fields(name), "--help")...)
	if code != 0 {
		t.Fatalf("%s --help: exit %d %s", name, code, stderr)
	}
	return out
}

// Every command and subcommand has its page (X --help): at most 20
// lines of at most 80 columns, with Usage, Options and Examples, the
// options the command takes, no pointer to the removed help topics;
// vmchamp help X prints the same page.
func TestHelpPages(t *testing.T) {
	names := pageNames()
	for name := range pages {
		if !slices.Contains(names, name) {
			t.Errorf("page %s is not in its parent's Commands", name)
		}
	}
	for _, name := range names {
		words := strings.Fields(name)
		out := helpOut(t, name)
		if n := strings.Count(out, "\n"); n > 20 {
			t.Errorf("%s --help: %d lines, at most 20", name, n)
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
		for _, s := range []string{"vmchamp help ", "More:", "human"} {
			if strings.Contains(strings.ToLower(out), strings.ToLower(s)) {
				t.Errorf("%s --help says %q:\n%s", name, s, out)
			}
		}
		// Placeholders are UPPERCASE, not <name>.
		if m := regexp.MustCompile(`<[a-zA-Z]`).FindString(out); m != "" {
			t.Errorf("%s --help: a placeholder in <>:\n%s", name, out)
		}
		if n := strings.Count(strings.SplitN(out, "\nExamples:\n", 2)[1], "\n"); n < 1 || n > 3 {
			t.Errorf("%s --help: %d examples, want 1 to 3", name, n)
		}
		// --help between the words gives the same page, and so does
		// vmchamp help WORDS.
		if len(words) > 1 {
			mixed := append([]string{words[0], "--help"}, words[1:]...)
			if got, _, _ := runMain(t, mixed...); got != out {
				t.Errorf("%q: not the page of %s", mixed, name)
			}
		}
		if got, _, code := runMain(t, append([]string{"help"}, words...)...); code != 0 || got != out {
			t.Errorf("help %s: exit %d, not the page of %s --help:\n%s", name, code, name, got)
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

// guideHead is the heading in guide/ above the Usage block of page
// name: ## Usage for a command, ## vmchamp X Y for a subcommand.
func guideHead(name string) string {
	if parentPage(name) == "" {
		return "## Usage"
	}
	return "## vmchamp " + name
}

// guideBlock finds the ```text block after the line head in md: the
// offsets of its content.
func guideBlock(md, head string) (from, to int, ok bool) {
	i := strings.Index(md, "\n"+head+"\n")
	if i < 0 {
		return 0, 0, false
	}
	rest := md[i+len(head)+2:]
	open := "\n```text\n"
	j := strings.Index("\n"+rest, open)
	if j < 0 || strings.TrimSpace(rest[:j]) != "" {
		return 0, 0, false
	}
	from = i + len(head) + 2 + j + len(open) - 1
	end := strings.Index(md[from:], "```\n")
	if end < 0 || (end > 0 && md[from+end-1] != '\n') {
		return 0, 0, false
	}
	return from, from + end, true
}

// guideTopics are the guide's pages that are of no command.
var guideTopics = []string{"environment"}

// Each command has its page in guide/ (guide/X.md), each subcommand
// its section there, each with the command's --help in a ```text block
// under its heading, as it is now (-update writes them); no section of
// a command that is gone, no page of none (but guideTopics);
// guide/README.md links every page.
func TestGuideUsage(t *testing.T) {
	files := map[string]string{} // guide file: its text
	for _, name := range pageNames() {
		path := filepath.Join(guideDir, strings.Fields(name)[0]+".md")
		md, ok := files[path]
		if !ok {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Errorf("command %s has no guide page: %v", name, err)
				continue
			}
			md = string(b)
		}
		from, to, ok := guideBlock(md, guideHead(name))
		if !ok {
			t.Errorf("%s: no %q with a ```text block under it", path, guideHead(name))
			files[path] = md
			continue
		}
		out := helpOut(t, name)
		if md[from:to] != out {
			if *update {
				md = md[:from] + out + md[to:]
			} else {
				t.Errorf("%s: the Usage block of %s is stale (go test ./cmd/vmchamp -run TestGuideUsage -update)", path, name)
			}
		}
		files[path] = md
	}
	if *update {
		for path, md := range files {
			if err := os.WriteFile(path, []byte(md), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	// No section of a subcommand that is not there, no page of a
	// command that is not there.
	entries, err := os.ReadDir(guideDir)
	if err != nil {
		t.Fatal(err)
	}
	readme, err := os.ReadFile(filepath.Join(guideDir, "README.md"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		n, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok || n == "README" {
			continue
		}
		if _, ok := findDoc(n); !ok && !slices.Contains(guideTopics, n) {
			t.Errorf("guide/%s is of no command", e.Name())
		}
		if !strings.Contains(string(readme), "("+e.Name()+")") {
			t.Errorf("guide/README.md does not link %s", e.Name())
		}
		b, _ := os.ReadFile(filepath.Join(guideDir, e.Name()))
		for _, m := range regexp.MustCompile(`(?m)^## vmchamp (.+)$`).FindAllStringSubmatch(string(b), -1) {
			if _, ok := pages[m[1]]; !ok || parentPage(m[1]) == "" {
				t.Errorf("guide/%s: a section of %q, which is no subcommand", e.Name(), m[1])
			}
		}
		if strings.Contains(string(b), "vmchamp help") {
			t.Errorf("guide/%s names vmchamp help", e.Name())
		}
	}
}

// The overview: its golden file; it explains [NAME | DIR] and
// unattended once, and points to the guide.
func TestHelpOverview(t *testing.T) {
	out, _, code := runMain(t, "--help")
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	golden(t, filepath.Join("testdata", "help", "overview.txt"), out)
	// vmchamp help, help --help and help help are the overview too.
	for _, args := range [][]string{{"-h"}, {"help"}, {"help", "--help"}, {"help", "help"}} {
		if got, _, _ := runMain(t, args...); got != out {
			t.Errorf("vmchamp %q differs from vmchamp --help", args)
		}
	}
	// The version as --version says it, then the README's tagline; the
	// options vmchamp itself takes; VMCHAMP_DIR in one line.
	ver, _, _ := runMain(t, "--version")
	head := "VmChamp " + strings.TrimPrefix(strings.TrimSpace(ver), "vmchamp ") + " · " + tagline
	if got := strings.Join(strings.Fields(strings.SplitN(out, "\n\n", 2)[0]), " "); got != head {
		t.Errorf("overview starts with %q, want %q", got, head)
	}
	for _, s := range []string{"\nOptions:\n  -h, --help   show this help\n  --version    print vmchamp's version\n",
		"\nEnvironment:\n  VMCHAMP_DIR  keep vmchamp's files in this directory\n",
		"\nDocs: " + guideURL + "\n"} {
		if !strings.Contains(out, s) {
			t.Errorf("overview lacks %q", s)
		}
	}
	for _, l := range strings.Split(out, "\n") {
		if n := len([]rune(l)); n > 80 {
			t.Errorf("overview: line of %d: %q", n, l)
		}
	}
	for _, s := range []string{"[NAME | DIR] is a project", "vmchamp unattended COMMAND prints JSON"} {
		if strings.Count(out, s) != 1 {
			t.Errorf("overview: %q not once", s)
		}
	}
	if strings.Contains(out, "vmchamp help") {
		t.Errorf("overview names vmchamp help:\n%s", out)
	}
}

// help of something that is no command: an error, exit 2; so is an
// unknown command itself. Other names of commands work there too.
func TestHelpUnknown(t *testing.T) {
	for _, args := range [][]string{{"nope"}, {"nope", "start"}} {
		_, stderr, code := runMain(t, append([]string{"help"}, args...)...)
		if code != 2 || !strings.Contains(stderr, `unknown command "nope"`) {
			t.Errorf("help %q: exit %d %s", args, code, stderr)
		}
	}
	if _, stderr, code := runMain(t, "nope"); code != 2 || !strings.Contains(stderr, `unknown command "nope"`) {
		t.Errorf("nope: exit %d %s", code, stderr)
	}
	if out, _, code := runMain(t, "help", "ps"); code != 0 || out != helpOut(t, "ls") {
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
	if err := os.WriteFile(set, []byte("backend = \"container\"\n"), 0o600); err != nil {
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

// The pager of logs: $PAGER, and whether it is less (by its name, with
// arguments too).
func TestPagerCommand(t *testing.T) {
	for pg, want := range map[string]bool{"less": true, "less -R": true, "/usr/bin/less -FRX": true, "more": false, "most": false, "lessfile": false} {
		t.Setenv("PAGER", pg)
		if got, less := pagerCommand(); got != pg || less != want {
			t.Errorf("PAGER=%q: %q, less %v", pg, got, less)
		}
	}
}
