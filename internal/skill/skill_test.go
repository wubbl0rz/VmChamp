package skill

import (
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"
)

// Both skills follow the Agent Skills spec (agentskills.io/specification):
// name and description only (unknown keys are rejected), as plain
// one-line YAML scalars, and a body under 500 lines.
func TestFrontmatter(t *testing.T) {
	nameRE := regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	for kind, s := range map[string]string{MachineName: Machine, HostName: Host} {
		t.Run(kind, func(t *testing.T) {
			rest, ok := strings.CutPrefix(s, "---\n")
			if !ok {
				t.Fatal("no frontmatter at the start")
			}
			front, body, ok := strings.Cut(rest, "\n---\n")
			if !ok {
				t.Fatal("frontmatter does not end")
			}
			keys := map[string]string{}
			for _, l := range strings.Split(front, "\n") {
				k, v, ok := strings.Cut(l, ": ")
				if !ok {
					t.Fatalf("not a key: value line: %q", l)
				}
				if _, dup := keys[k]; dup {
					t.Errorf("key %s twice", k)
				}
				keys[k] = v
				if strings.Contains(v, ": ") || strings.Contains(v, " #") || strings.ContainsAny(v[:1], "[]{}'\"&*!|>%@`#,?:-") || v != strings.TrimSpace(v) {
					t.Errorf("%s is not a plain YAML scalar: %q", k, v)
				}
			}
			if len(keys) != 2 || keys["name"] == "" || keys["description"] == "" {
				t.Errorf("want exactly name and description, got %q", keys)
			}
			if n := keys["name"]; n != kind || len(n) > 64 || !nameRE.MatchString(n) {
				t.Errorf("name %q: want %q", n, kind)
			}
			if n := utf8.RuneCountInString(keys["description"]); n > 1024 {
				t.Errorf("description has %d characters, more than 1024", n)
			}
			if n := strings.Count(body, "\n"); n >= 500 {
				t.Errorf("body has %d lines, 500 or more", n)
			}
			if !strings.HasSuffix(body, "\n") || strings.TrimSpace(body) == "" {
				t.Error("body empty or without a final newline")
			}
		})
	}
}

// The machine skill names what the agent may need to find it by, and
// tells it never to get around the network rules.
func TestMachineContent(t *testing.T) {
	_, rest, _ := strings.Cut(Machine, "description: ")
	desc, _, _ := strings.Cut(rest, "\n")
	for _, w := range []string{"vmchamp", "vmchamp-info", "filtered", "pip", "npm", "git", "curl", "network rules", "docker", "port forward", "clipboard", "editor"} {
		if !strings.Contains(strings.ToLower(desc), w) {
			t.Errorf("description lacks the trigger %q", w)
		}
	}
	for _, w := range []string{
		"vmchamp-info --json", "vmchamp-open", "vmchamp-copy", "vmchamp-forward [hostport:]port", "--stop", "--list",
		"vmchamp filter add allow name/https pypi.org:@https", "vmchamp filter add --top", "allow ip/tcp github.com:@ssh", "allow ip/tcp @host:5432",
		"Do NOT try to get around it", "never add, approve or edit rules", "vmchamp setup", "ssh root.NAME.vmchamp", "IPv6",
		"no `docker` command", // the feature podman: run podman
		"`kind` (`vm` or `container`), `engine` (a container's: `docker` or\n  `podman`)", // vmchamp-info's
		"`vmchamp setup notify=no`", "`AF_ALG`\n  (EPERM)", "`sudo reboot`", "`@docker-ce`",
	} {
		if !strings.Contains(Machine, w) {
			t.Errorf("the machine skill lacks %q", w)
		}
	}
	// Removed commands must not come back.
	for _, w := range []string{"vmchamp-install", "edit --rules", "vmchamp network ", "--for ", "vmchamp-secret", "`m` switches"} {
		if strings.Contains(Machine, w) || strings.Contains(Host, w) {
			t.Errorf("a skill still names %q", w)
		}
	}
	// vmchamp-info has kind and engine, no backend.
	if strings.Contains(Machine, "`backend`") {
		t.Error("the machine skill still names vmchamp-info's backend")
	}
}

// Two skills, two names: each description says which side it is for
// and names the other skill, and so does each text. They speak of the
// user, never of a human.
func TestTwoSkills(t *testing.T) {
	if HostName == MachineName {
		t.Fatal("the skills have one name")
	}
	desc := func(s string) string {
		_, rest, _ := strings.Cut(s, "description: ")
		d, _, _ := strings.Cut(rest, "\n")
		return d
	}
	for _, c := range []struct{ s, side, other string }{
		{Host, "On the host", "the skill " + MachineName},
		{Machine, "Inside a vmchamp machine", "the skill " + HostName + "."},
	} {
		if d := desc(c.s); !strings.HasPrefix(d, c.side) || !strings.Contains(d, c.other) {
			t.Errorf("description does not start with %q or lacks %q: %s", c.side, c.other, d)
		}
		if strings.Contains(strings.ToLower(c.s), "human") {
			t.Errorf("a skill says human:\n%s", desc(c.s))
		}
	}
	if !strings.Contains(Host, "`vmchamp-machine`") || !strings.Contains(Machine, "The other skill, `vmchamp`,") {
		t.Error("a skill's text does not name the other")
	}
	// In the machine, features come from vmchamp features add on the
	// host, the network mode from vmchamp setup network=.
	for _, w := range []string{"`vmchamp features add NAME` on the host", "`vmchamp setup network=MODE`", "`vmchamp features add docker`"} {
		if !strings.Contains(Machine, w) {
			t.Errorf("the machine skill lacks %q", w)
		}
	}
	if strings.Contains(Machine, "`vmchamp setup` on the host") || strings.Contains(Machine, "`vmchamp setup` on the\n") {
		t.Error("the machine skill still sends to vmchamp setup")
	}
	// The host skill covers the newer commands and flags.
	for _, w := range []string{"--detach", "pass `--yes` on your own", "`vmchamp features add docker`", "vmchamp setup KEY=VALUE", "projects/NAME-xxxxxxxx.toml",
		"config.toml", "`vmchamp self config user=champ`", "--console", "journalctl", "experimental", "vmchamp COMMAND --help", "root.NAME.vmchamp",
		"`vmchamp setup notify=no`", "`vmchamp self upgrade --check` only reads", "(apt, dnf, the AUR)", "`made_by_newer`", "`vmchamp self uninstall`", "`vmchamp self repair`"} {
		if !strings.Contains(Host, w) {
			t.Errorf("the host skill lacks %q", w)
		}
	}
}
