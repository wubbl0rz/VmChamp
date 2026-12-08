package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/wubbl0rz/VmChamp/internal/engine"
	"github.com/wubbl0rz/VmChamp/internal/project"
	"github.com/wubbl0rz/VmChamp/internal/settings"
)

// compWords are the candidates of filterComplete for words (the last
// the one completed).
func compWords(words ...string) []string {
	var b strings.Builder
	filterComplete(context.Background(), &b, words)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if w, _, _ := strings.Cut(l, "\t"); w != "" {
			out = append(out, w)
		}
	}
	return out
}

// helpOptions are the options vmchamp name --help lists: the flag set
// the command itself builds, not commandFlags.
// A command whose page lists its subcommands (self) has the options of
// those (optionsPage).
func helpOptions(t *testing.T, name string) []string {
	t.Helper()
	if subs := optionsPage[name]; subs != nil {
		var out []string
		for _, sub := range subs {
			out = append(out, helpOptions(t, sub)...)
		}
		return out
	}
	stdout, stderr, code := runMain(t, append(strings.Fields(name), "--help")...)
	if code != 0 {
		t.Fatalf("%s --help: exit %d, %s", name, code, stderr)
	}
	_, opts, ok := strings.Cut(stdout, "\nOptions:\n")
	if !ok {
		t.Fatalf("%s --help has no options:\n%s", name, stdout)
	}
	var out []string
	for _, m := range regexp.MustCompile(`(?m)^  (--[a-z][a-z0-9-]*)`).FindAllStringSubmatch(opts, -1) {
		if m[1] != "--help" {
			out = append(out, m[1])
		}
	}
	return out
}

// optionsPage are the pages with the options of a command whose own
// page lists its subcommands.
var optionsPage = map[string][]string{"self": {"self status", "self upgrade", "self config", "self rebuild", "self repair", "self uninstall"}}

// freeValues are the options whose value is free text, with no
// candidates to offer: the rest must offer some.
var freeValues = map[string]bool{"filter --note": true}

// Every command, subcommand and option of the CLI completes: the options
// each command's own --help lists (its real flag set) are in its
// completion, each with candidates for its value unless it is free
// text; filter's (completed by filterComplete) each where its usage
// says it belongs; filter's and filter groups' subcommands, features'
// and config's are offered. A new option or subcommand without
// completion fails here.
func TestCompletionCoversCLI(t *testing.T) {
	cmds := compCommands()
	for _, d := range docs {
		c := findComp(t, cmds, d.name)
		for _, o := range helpOptions(t, d.name) {
			n := strings.TrimPrefix(o, "--")
			if c.dynamic != "" {
				continue // below
			}
			i := slices.IndexFunc(c.flags, func(f compFlag) bool { return f.name == n })
			if i < 0 {
				t.Errorf("%s %s: not in its completion", d.name, o)
				continue
			}
			f := c.flags[i]
			if !f.boolean && len(f.values) == 0 && !freeValues[d.name+" "+o] {
				t.Errorf("%s %s takes a value but completion offers none", d.name, o)
			}
		}
	}
	// filter: each option where its usage says ("add: …", "groups
	// show: …", "filter, filter add: …").
	fl, _ := filterFlags()
	ctxRe := regexp.MustCompile(`(?:^|; )([a-z][a-z ,]*): `)
	fl.VisitAll(func(f *flag.Flag) {
		if f.Usage == "" && shortFlags["filter "+f.Name] != "" {
			return // a short name, shown by its long one
		}
		ms := ctxRe.FindAllStringSubmatch(strings.Join(strings.Fields(f.Usage), " "), -1)
		if len(ms) == 0 {
			t.Errorf("filter --%s: its usage says not of which subcommand (as \"add: …\")", f.Name)
		}
		for _, m := range ms {
			for _, place := range strings.Split(m[1], ", ") {
				w := strings.Fields(strings.TrimPrefix(strings.TrimPrefix(place, "filter"), " "))
				sub, gsub := "", ""
				if len(w) > 0 {
					sub = w[0]
				}
				if len(w) > 1 {
					gsub = w[1]
				}
				words := []string{}
				if sub != "" {
					words = append(words, sub)
				}
				if gsub != "" {
					words = append(words, gsub)
				}
				if got := compWords(append(words, "--")...); !slices.Contains(got, "--"+f.Name) {
					t.Errorf("filter %s --: no --%s in %q", strings.Join(words, " "), f.Name, got)
				}
				if !isBool(f) && !freeValues["filter --"+f.Name] {
					if got := compWords(append(words, "--"+f.Name, "")...); len(got) == 0 {
						t.Errorf("filter %s --%s: no value offered", strings.Join(words, " "), f.Name)
					}
				}
			}
		}
	})
	for _, s := range filterSubs {
		if !slices.Contains(compWords(""), s) || filterSubDescs[s] == "" {
			t.Errorf("filter %s: not offered (with a description)", s)
		}
	}
	for _, s := range groupsSubs {
		if !slices.Contains(compWords("groups", ""), s) || groupsSubDescs[s] == "" {
			t.Errorf("filter groups %s: not offered (with a description)", s)
		}
	}
	// The others' subcommands and values are the lists the commands
	// take.
	// features: its subcommands, each option after its subcommand,
	// with values.
	for _, s := range featuresCommands {
		if !slices.Contains(featuresWords(t, ""), s) || featuresSubDescs[s] == "" {
			t.Errorf("features %s: not offered (with a description)", s)
		}
	}
	ffl, _ := featuresFlags()
	ffl.VisitAll(func(f *flag.Flag) {
		found := false
		for _, sub := range append([]string{""}, featuresCommands...) {
			if !slices.Contains(featuresFlagNames(sub), f.Name) {
				continue
			}
			found = true
			words := []string{"--"}
			if sub != "" {
				words = []string{sub, "x", "--"}
			}
			if got := featuresWords(t, words...); !slices.Contains(got, "--"+f.Name) {
				t.Errorf("features %q: no --%s in %q", words, f.Name, got)
			}
			if !isBool(f) {
				if got := featuresWords(t, sub, "x", "--"+f.Name, ""); len(got) == 0 {
					t.Errorf("features %s --%s: no value offered", sub, f.Name)
				}
			}
		}
		if !found {
			t.Errorf("features --%s: of no subcommand (featuresFlagNames)", f.Name)
		}
	})
	if c := findComp(t, cmds, "network"); !slices.Equal(c.args, networkModes) {
		t.Errorf("network: args %q", c.args)
	}
	if c := findComp(t, cmds, "completion"); len(c.args) != len(compShells) {
		t.Errorf("completion: args %q", c.args)
	}
	// Positionals with values of their own.
	for _, c := range []struct {
		words []string
		want  string
	}{
		{[]string{"add", "--for", ""}, "10m"},
		{[]string{"add", "--at", ""}, "1"},
		{[]string{"blocked", "--since", ""}, "1h"},
		{[]string{"blocked", "--kind", ""}, "dns"},
		{[]string{"add", ""}, "allow"},
		{[]string{"add", "allow", ""}, "name/https"},
		{[]string{"add", "allow", "name/https", ""}, "@github:"},
		{[]string{"add", "allow", "name/https", "@github:"}, "@github:@https"},
		{[]string{"test", ""}, "https://"},
		{[]string{"groups", "show", ""}, "@github"},
		{[]string{"groups", "show", ""}, "@lan"},
	} {
		if got := compWords(c.words...); !slices.Contains(got, c.want) {
			t.Errorf("filter %q: no %s in %q", c.words, c.want, got)
		}
	}
	// vmchamp unattended is for programs: not completed, as said.
	for _, c := range cmds {
		if c.name == "unattended" || slices.Contains(c.args, "unattended") {
			t.Errorf("unattended is completed: %+v", c)
		}
	}
}

// A number or name that stands for something completes with what it
// stands for, and only the value goes into the line, in every shell:
// filter rm's rule numbers (in order, 10 after 9, t1 last) with their
// rule, note and time left; add --at's; network's modes and --for's
// durations; features' subcommands and names; machine names with their
// state (rm's: not those on the line already). bash lists them as "2  (rule)", cut to $COLUMNS, and gives the
// bare value where one alone fits (bash inserts it) or in a menu
// completion; zsh and fish describe them their own way. A word of a
// command's that is another command's name (filter rm, features rm)
// does not bring in that command's candidates (rm's machine names): the
// command is the first word (words). The scripts are those of the real
// commands; a fake vmchamp (compExe) answers internal complete with what
// filterComplete gives for a project with rules.
func TestCompletionDescribed(t *testing.T) {
	p := isolatedProject(t)
	t.Chdir(p.Dir)
	path, _ := p.RulesFile()
	os.MkdirAll(filepath.Dir(path), 0o755)
	rules := "allow name/https pypi.org:@https\nallow name/http @debian:@http # for the mirrors\n"
	for i := 3; i <= 10; i++ {
		rules += fmt.Sprintf("allow name/https host%d.example.com:@https\n", i)
	}
	os.WriteFile(path, []byte(rules), 0o600)
	if err := timedAdd(p, io.Discard, "allow name/https example.org:@https", 10*time.Minute, false); err != nil {
		t.Fatal(err)
	}
	// The fake answers what filterComplete answers here, two machines,
	// the features.
	answers := map[string]string{machineNames: "app\trunning · ~/src/app · vm\ntool\tstopped · ~/src/tool · container\n"}
	for _, words := range [][]string{{"rm", ""}, {"rm", "2"}, {"rm", "1"}, {"add", "--at", ""}} {
		var b strings.Builder
		filterComplete(context.Background(), &b, words)
		answers["internal complete filter "+strings.Join(words, " ")] = b.String()
	}
	// A feature of the user's; the project has build and it.
	fdir, _ := project.FeaturesDir()
	os.MkdirAll(fdir, 0o700)
	os.WriteFile(filepath.Join(fdir, "rg.toml"), []byte("summary = \"ripgrep\"\npackages = { default = [\"ripgrep\"] }\n"), 0o600)
	set, _ := p.SettingsFile()
	if err := (&settings.Settings{Backend: engine.BackendContainer, Features: "build,rg"}).Save(set, p.Dir); err != nil {
		t.Fatal(err)
	}
	for _, words := range [][]string{{""}, {"edit", ""}, {"edit", "rg"}, {"delete", ""}, {"rm", ""}, {"add", ""}} {
		var b strings.Builder
		featuresComplete(context.Background(), &b, words)
		answers["internal complete features "+strings.Join(words, " ")] = b.String()
	}
	// move is completed by vmchamp itself too (its --relink orphans).
	for _, words := range [][]string{{"app", "--"}} {
		var b strings.Builder
		moveComplete(context.Background(), &b, words)
		answers["internal complete move "+strings.Join(words, " ")] = b.String()
	}
	feats := slices.DeleteFunc(featureCands(), func(c cand) bool { return c.word != "rg" }) // yours
	fakeCompExe(t, answers)
	rm := compWords("rm", "")
	if want := []string{"1", "2", "3", "4", "5", "6", "7", "8", "9", "10", "t1"}; !slices.Equal(rm, want) {
		t.Fatalf("filter rm: %q, want %q", rm, want)
	}
	if len(feats) != 1 {
		t.Fatalf("features: %q", feats)
	}
	cmds := compCommands()
	words := []struct{ line, want, not string }{
		{"vmchamp rm ", "tool", ""},
		// A name on the line already is not offered again.
		{"vmchamp rm app ", "tool", "running · ~/src/app"},
		{"vmchamp rm --yes tool ", "app", "stopped · ~/src/tool"},
		{"vmchamp filter rm ", "t1", "~/src/"},
		{"vmchamp filter rm 1 ", "", "~/src/"},
		// rm: the project's; add: the others that fit (not docker:
		// vm only); delete: yours.
		{"vmchamp features rm ", "build", "chrome"},
		// Options after the positionals too, as vmchamp takes them
		// (parseInterspersed): logs app --follow.
		{"vmchamp logs app -", "--follow", ""},
		{"vmchamp status app --", "--verbose", ""},
		{"vmchamp start app --", "--recreate", ""},
		{"vmchamp rm app --", "--yes", ""},
		{"vmchamp move app --", "--yes", ""},
		{"vmchamp network app --", "--for", ""},
		{"vmchamp completion zsh --", "--install", ""},
		{"vmchamp features add ", "chrome", "docker"},
		{"vmchamp features add ", "podman", "build"},
		{"vmchamp features delete ", "rg", "build"},
	}

	t.Run("bash", func(t *testing.T) {
		script := bashScript(t, cmds)
		complete := func(line string, env ...string) []string {
			t.Helper()
			return bashComplete(t, script, p.Dir, env, line)[0]
		}
		got := complete("vmchamp filter rm ", "COLUMNS=200")
		if len(got) != len(rm) || got[0] != "1   (allow name/https pypi.org:@https)" ||
			got[1] != "2   (allow name/http @debian:@http  # for the mirrors)" ||
			got[9] != "10  (allow name/https host10.example.com:@https)" ||
			!regexp.MustCompile(`^t1  \(allow name/https example\.org:@https · timed, (9|10) min left\)$`).MatchString(got[10]) {
			t.Errorf("filter rm: %q", got)
		}
		// One fits: the bare number, which bash inserts (with a space).
		if got := complete("vmchamp filter rm 2"); !slices.Equal(got, []string{"2"}) {
			t.Errorf("filter rm 2: %q", got)
		}
		// Several fit what is typed: listed; their common start is the
		// number typed, so bash inserts nothing of a description.
		if got := complete("vmchamp filter rm 1"); len(got) != 2 || !strings.HasPrefix(got[0], "1   (") || !strings.HasPrefix(got[1], "10  (") {
			t.Errorf("filter rm 1: %q", got)
		}
		// A menu completion inserts each in turn: bare.
		if got := complete("vmchamp filter rm ", "COMP_TYPE=37"); !slices.Equal(got, rm) {
			t.Errorf("filter rm, menu completion: %q", got)
		}
		// Cut to the terminal's width.
		narrow := complete("vmchamp filter rm ", "COLUMNS=40")
		for _, l := range narrow {
			if n := utf8.RuneCountInString(l); n > 40-2 {
				t.Errorf("COLUMNS=40: %q is %d wide", l, n)
			}
		}
		if len(narrow) < 10 || narrow[9] != "10  (allow name/https host10.example…)" {
			t.Errorf("COLUMNS=40: %q", narrow)
		}
		for _, c := range []struct{ line, want string }{
			{"vmchamp filter add --at ", "2   (before: allow name/http @debian:@http  # for the mirrors)"},
			{"vmchamp network ", "internet  (" + networkModeDescs["internet"] + ")"},
			{"vmchamp network --for ", "10m  (this mode for 10m, then back to its own)"},
			{"vmchamp features ", "test    (" + featuresSubDescs["test"] + ")"},
			{"vmchamp start ", "tool  (stopped · ~/src/tool · container)"},
			{"vmchamp network a", "app  (running · ~/src/app · vm)"},
			{"vmchamp features edit ", feats[0].word},
		} {
			if got := complete(c.line, "COLUMNS=500"); !slices.ContainsFunc(got, func(g string) bool { return strings.HasPrefix(g, c.want) }) {
				t.Errorf("%q: no %q in %q", c.line, c.want, got)
			}
		}
		for _, c := range []struct{ line, want string }{
			{"vmchamp start t", "tool"},
			{"vmchamp network i", "internet"},
			{"vmchamp features edit " + feats[0].word, feats[0].word},
		} {
			if got := complete(c.line); !slices.Equal(got, []string{c.want}) {
				t.Errorf("%q: %q, want only %s", c.line, got, c.want)
			}
		}
		for _, c := range words {
			checkHits(t, c.line, strings.Join(complete(c.line), "\n"), c.want, c.not)
		}
	})

	t.Run("zsh", func(t *testing.T) {
		cases := []struct{ line, want, not string }{
			{"vmchamp filter rm ", "2   -- allow name/http @debian:@http  # for the mirrors", "allow\n"},
			{"vmchamp filter rm ", "10  -- allow name/https host10.example.com:@https", ""},
			{"vmchamp filter rm ", "t1  -- allow name/https example.org:@https · timed, ", ""},
			{"vmchamp filter add --at ", "1   -- before: allow name/https pypi.org:@https", ""},
			{"vmchamp network ", "internet  -- " + networkModeDescs["internet"], ""},
			{"vmchamp network --for ", "10m  -- this mode for 10m, then back to its own", ""},
			{"vmchamp features ", "-- " + featuresSubDescs["test"], ""},
			{"vmchamp features edit ", feats[0].word, ""},
			{"vmchamp start ", "tool  -- stopped · ~/src/tool · container", ""},
			// A mode or a machine: one spec (_arguments refuses two).
			{"vmchamp network ", "app       -- running · ~/src/app · vm", ""},
			{"vmchamp network ", "all       -- " + networkModeDescs["all"], ""},
		}
		cases = append(cases, words...)
		var lines []string
		for _, c := range cases {
			lines = append(lines, c.line)
		}
		for i, got := range zshComplete(t, cmds, "source", p.Dir, lines...) {
			checkHits(t, cases[i].line, got, cases[i].want, cases[i].not)
		}
	})

	t.Run("fish", func(t *testing.T) {
		cases := []struct{ line, want string }{
			{"vmchamp filter rm 2", "2\tallow name/http @debian:@http  # for the mirrors"},
			{"vmchamp filter add --at ", "1\tbefore: allow name/https pypi.org:@https"},
			{"vmchamp network ", "internet\t" + networkModeDescs["internet"]},
			{"vmchamp network --for ", "10m\tthis mode for 10m, then back to its own"},
			{"vmchamp features ", "test\t" + featuresSubDescs["test"]},
			{"vmchamp features edit ", feats[0].word + "\t" + feats[0].desc},
			{"vmchamp start ", "tool\tstopped · ~/src/tool · container"},
		}
		lines := []string{"vmchamp filter rm "}
		for _, c := range cases {
			lines = append(lines, c.line)
		}
		for _, c := range words {
			lines = append(lines, c.line)
		}
		outs := fishComplete(t, cmds, p.Dir, lines...)
		got := strings.Split(strings.TrimSuffix(outs[0], "\n"), "\n")
		var rmWords []string
		for _, l := range got {
			w, _, _ := strings.Cut(l, "\t")
			rmWords = append(rmWords, w)
		}
		if !slices.Equal(rmWords, rm) || got[1] != "2\tallow name/http @debian:@http  # for the mirrors" {
			t.Errorf("filter rm (in order, described): %q", got)
		}
		for i, c := range cases {
			if got := strings.Split(strings.TrimSuffix(outs[1+i], "\n"), "\n"); !slices.Contains(got, c.want) {
				t.Errorf("%q: no %q in %q", c.line, c.want, got)
			}
		}
		for i, c := range words {
			checkHits(t, c.line, outs[1+len(cases)+i], c.want, c.not)
		}
	})
}
