package main

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/config"
	"github.com/wubbl0rz/VmChamp/internal/settings"
	"github.com/wubbl0rz/VmChamp/internal/skill"
)

// skillCommands are the vmchamp command lines of a skill: the code
// spans and the indented code lines that start with "vmchamp " (a
// comment after two spaces cut off), whitespace made one space.
func skillCommands(md string) []string {
	var cmds []string
	add := func(s string) {
		s = strings.Join(strings.Fields(s), " ")
		if strings.HasPrefix(s, "vmchamp ") {
			cmds = append(cmds, s)
		}
	}
	for _, m := range regexp.MustCompile("`([^`]+)`").FindAllStringSubmatch(md, -1) {
		add(m[1])
	}
	for _, m := range regexp.MustCompile(`(?m)^    (vmchamp .*)$`).FindAllStringSubmatch(md, -1) {
		l, _, _ := strings.Cut(m[1], "  #")
		add(l)
	}
	return cmds
}

// Every vmchamp command line in the skills (the host skill's, and the
// host commands the machine skill tells the agent to ask the user for)
// names a command and subcommand there are, options that command takes
// (by its page, which TestHelpPages holds to the flag sets), and for
// setup and self config KEY=VALUE keys there are. Placeholders
// (UPPERCASE, [ ], alternatives a|b) are taken apart; an option in
// them counts too.
func TestSkillCommandLines(t *testing.T) {
	names := pageNames()
	keys := map[string][]string{"setup": settings.SetupKeys()}
	for _, k := range config.Keys {
		keys["self config"] = append(keys["self config"], k.Name)
	}
	optRE := regexp.MustCompile(`(?m)^  (?:-([a-z]), )?--([a-z][a-z0-9-]*)`)
	wordRE := regexp.MustCompile(`^[a-z][a-z-]*$`)
	for kind, md := range map[string]string{"host": skill.Host, "machine": skill.Machine} {
		cmds := skillCommands(md)
		if len(cmds) < 10 {
			t.Errorf("%s skill: only %d command lines found: %q", kind, len(cmds), cmds)
		}
		for _, line := range cmds {
			words := strings.Fields(line)[1:]
			// vmchamp --help, --version; vmchamp COMMAND: a placeholder.
			if words[0] == "--help" || words[0] == "--version" || words[0] == strings.ToUpper(words[0]) {
				continue
			}
			// The page: the longest run of words that names one.
			page, n := "", 0
			for i := 1; i <= len(words); i++ {
				if c := strings.Join(words[:i], " "); slices.Contains(names, c) {
					page, n = c, i
				}
			}
			if page == "" {
				t.Errorf("%s skill: %q: no such command", kind, line)
				continue
			}
			// A command that wants a COMMAND gets one of its own.
			p := pages[page]
			if n < len(words) && strings.Contains(strings.Join(p.usage, "\n"), page+" COMMAND") {
				for _, c := range strings.Split(words[n], "|") {
					if wordRE.MatchString(c) && !slices.Contains(p.cmds, c) {
						t.Errorf("%s skill: %q: %s has no command %q", kind, line, page, c)
					}
				}
			}
			long, short := map[string]bool{"help": true}, map[string]bool{"h": true}
			_, opts, _ := strings.Cut(helpOut(t, page), "\nOptions:\n")
			for _, m := range optRE.FindAllStringSubmatch(opts, -1) {
				long[m[2]] = true
				if m[1] != "" {
					short[m[1]] = true
				}
			}
			for _, w := range words[n:] {
				for _, part := range strings.Split(strings.Trim(w, "[]().…,"), "|") {
					switch {
					case strings.HasPrefix(part, "--"):
						if name, _, _ := strings.Cut(part[2:], "="); !long[name] {
							t.Errorf("%s skill: %q: %s takes no --%s", kind, line, page, name)
						}
					case strings.HasPrefix(part, "-") && len(part) > 1:
						if !short[part[1:]] {
							t.Errorf("%s skill: %q: %s takes no %s", kind, line, page, part)
						}
					case strings.Contains(part, "=") && keys[page] != nil:
						if k, _, _ := strings.Cut(part, "="); k != strings.ToUpper(k) && !slices.Contains(keys[page], k) {
							t.Errorf("%s skill: %q: %s has no key %q", kind, line, page, k)
						}
					}
				}
			}
		}
	}
}

// vmchamp skill prints the host skill, --machine the machine's, as
// they are; it is a visible command, completed like the others.
func TestSkillCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, c := range []struct {
		args []string
		want string
	}{{[]string{"skill"}, skill.Host}, {[]string{"skill", "--machine"}, skill.Machine}} {
		out, errOut, code := runMain(t, c.args...)
		if code != 0 || out != c.want || errOut != "" {
			t.Errorf("%q: exit %d, stderr %q, stdout the skill: %v", c.args, code, errOut, out == c.want)
		}
	}
	if skill.Host == skill.Machine {
		t.Error("the host and the machine skill are the same")
	}
	if _, errOut, code := runMain(t, "skill", "x"); code != 2 || !strings.Contains(errOut, "want no arguments") {
		t.Errorf("an argument: exit %d %q", code, errOut)
	}
	if out, _, _ := runMain(t, "--help"); !strings.Contains(out, "skill") {
		t.Error("skill not in the overview")
	}
	i := -1
	for j, c := range compCommands() {
		if c.name == "skill" {
			i = j
		}
	}
	if i < 0 || len(compCommands()[i].flags) != 1 || compCommands()[i].flags[0].name != "machine" {
		t.Error("skill not completed with --machine")
	}
}
