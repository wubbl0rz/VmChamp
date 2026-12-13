package plan

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gradient begins and ends at the stops and passes the middle one.
func TestGradient(t *testing.T) {
	s := logoStops(false)
	if g := gradient(s, 3); g[0] != s[0] || g[1] != s[1] || g[2] != s[2] {
		t.Errorf("3: %v, want the stops %v", g, s)
	}
	g := gradient(s, 9)
	if g[0] != s[0] || g[4] != s[1] || g[8] != s[2] {
		t.Errorf("9: %v", g)
	}
	if g := gradient(s, 1); len(g) != 1 || g[0] != s[0] {
		t.Errorf("1: %v", g)
	}
}

// ffModule is a module of the greeting's config.
type ffModule struct {
	Type     string            `json:"type"`
	KeyColor string            `json:"keyColor"`
	Key      string            `json:"key"`
	Format   string            `json:"format"`
	Color    map[string]string `json:"color"`
}

// parseFastfetch parses the greeting's JSONC modules; plain ones ("break") as types.
func parseFastfetch(t *testing.T, s string) []ffModule {
	t.Helper()
	var lines []string
	for _, l := range strings.Split(s, "\n") {
		if !strings.HasPrefix(l, "//") {
			lines = append(lines, l)
		}
	}
	var c struct{ Modules []json.RawMessage }
	if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &c); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, s)
	}
	ms := make([]ffModule, len(c.Modules))
	for i, raw := range c.Modules {
		if err := json.Unmarshal(raw, &ms[i].Type); err == nil {
			continue
		}
		if err := json.Unmarshal(raw, &ms[i]); err != nil {
			t.Fatal(err)
		}
	}
	return ms
}

// parseFastfetchLogo is the logo of the greeting's config.
func parseFastfetchLogo(t *testing.T, s string) (l struct {
	Type, Source string
	Color        map[string]string
}) {
	t.Helper()
	var lines []string
	for _, x := range strings.Split(s, "\n") {
		if !strings.HasPrefix(x, "//") {
			lines = append(lines, x)
		}
	}
	var c struct{ Logo json.RawMessage }
	if err := json.Unmarshal([]byte(strings.Join(lines, "\n")), &c); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(c.Logo, &l); err != nil {
		t.Fatal(err)
	}
	return l
}

// The greeting's logo, title, separator and keys use the logo gradient;
// keys run gold to orange so the last is not the filtered prompt's gold.
// Colors are SGR: the oldest fastfetch knows no #rrggbb.
func TestFastfetchJSON(t *testing.T) {
	const title = "champ@my-proj"
	for _, light := range []bool{false, true} {
		s := logoStops(light)
		c := fastfetchJSON(title, light, "/x/cup.txt")
		if strings.Contains(c, "#") {
			t.Errorf("light %v: a #color: %s", light, c)
		}
		ms := parseFastfetch(t, c)
		if len(ms) != 2+len(fastfetchModules)+1 {
			t.Fatalf("light %v: %d modules: %+v", light, len(ms), ms)
		}
		if m := ms[0]; m.Type != "title" || m.Color["user"] != s[0].sgr() || m.Color["host"] != s[2].sgr() || m.Color["at"] != "" {
			t.Errorf("light %v: title %+v", light, m)
		}
		sep := ms[1]
		if sep.Type != "custom" || strings.Count(sep.Format, "─") != len(title) ||
			!strings.HasPrefix(sep.Format, "\033["+s[0].sgr()+"m─") || !strings.HasSuffix(sep.Format, "\033["+s[2].sgr()+"m─\033[0m") ||
			strings.ContainsAny(sep.Format, "{}") {
			t.Errorf("light %v: separator %q", light, sep.Format)
		}
		keys := ms[2 : 2+len(fastfetchModules)]
		for i, m := range keys {
			if m.Type != fastfetchModules[i]["type"] || m.Key == "" || !strings.HasPrefix(m.KeyColor, "38;2;") {
				t.Errorf("light %v: module %d: %+v", light, i, m)
			}
		}
		if keys[0].KeyColor != s[2].sgr() || keys[len(keys)-1].KeyColor != s[0].sgr() {
			t.Errorf("light %v: keys from %s to %s", light, keys[0].KeyColor, keys[len(keys)-1].KeyColor)
		}
		if ms[len(ms)-1].Type != "break" {
			t.Errorf("light %v: ends with %+v", light, ms[len(ms)-1])
		}
		logo := parseFastfetchLogo(t, c)
		if logo.Type != "file" || logo.Source != "/x/cup.txt" {
			t.Errorf("light %v: logo %+v", light, logo)
		}
		if len(logo.Color) != 6 || logo.Color["1"] != s[0].sgr() || logo.Color["4"] != s[2].sgr() ||
			logo.Color["5"] != s[2].sgr() || logo.Color["6"] != "90" {
			t.Errorf("light %v: logo colors %v", light, logo.Color)
		}
	}
	if fastfetchJSON(title, false, "") == fastfetchJSON(title, true, "") {
		t.Error("light is dark")
	}
	if s := logoStops(false); s[0].sgr() != "38;2;240;150;72" || s[2].sgr() != "38;2;252;210;60" {
		t.Errorf("dark stops %v", s)
	}
	if s := logoStops(true); s[0].sgr() != "38;2;194;65;12" || s[2].sgr() != "38;2;173;99;0" {
		t.Errorf("light stops %v", s)
	}
}

// Setup writes every logo and both its configs for the user and the short
// hostname.
func TestSetupFastfetch(t *testing.T) {
	guestScript(t)
	m := newSetupMachine(t)
	m.run(Machine{User: "vmchamp-nobody", PubKey: "ssh-ed25519 AAAA k", Hostname: "my-proj.lan"})
	dir := filepath.Join(m.dir, "vmchamp", "fastfetch")
	for l, lines := range greetLogos {
		if got := m.read("vmchamp/fastfetch/" + l + ".txt"); got != greetLogoFile(lines) {
			t.Errorf("%s.txt: %q", l, got)
		}
		for u := 1; u <= 7; u++ {
			f := fmt.Sprintf("%s-%d.txt", l, u)
			if got := m.read("vmchamp/fastfetch/" + f); got != greetDotsFile(lines, u) {
				t.Errorf("%s: %q", f, got)
			}
		}
		for f, light := range map[string]bool{l + ".jsonc": false, l + "-light.jsonc": true} {
			got := m.read("vmchamp/fastfetch/" + f)
			if want := fastfetchJSON("vmchamp-nobody@my-proj", light, filepath.Join(dir, l+".txt")); got != want {
				t.Errorf("%s:\n%s\nwant\n%s", f, got, want)
			}
		}
	}
	if es, _ := os.ReadDir(dir); len(es) != 10*len(greetLogos) {
		t.Errorf("%d files in %s, want %d", len(es), dir, 10*len(greetLogos))
	}
}

// The greeting shows once, interactive on an ssh tty, outside tmux. A
// non-interactive source (RHEL's /etc/bashrc via ssh's command) does not
// mark the session greeted. A user or admin fastfetch config wins.
func TestFastfetchLogin(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	writeFile(t, filepath.Join(bin, "fastfetch"), "#!/bin/sh\necho \"FETCH $*\"\n", 0o755)
	// date as the picker asks it (%u %w %m %d): a Friday, the cup's day.
	writeFile(t, filepath.Join(bin, "date"), "#!/bin/sh\necho \"${FAKE_DATE:-5 5 03 13}\"\n", 0o755)
	home := filepath.Join(dir, "home")
	info, theme := filepath.Join(dir, "machine"), filepath.Join(dir, "theme")
	ffdir := filepath.Join(dir, "ff")
	dark, light := filepath.Join(ffdir, "cup.jsonc"), filepath.Join(ffdir, "cup-light.jsonc")
	sys := filepath.Join(dir, "etc-fastfetch", "config.jsonc")
	writeFile(t, dark, "{}", 0o644)
	writeFile(t, light, "{}", 0o644)
	script := filepath.Join(dir, "vmchamp-fastfetch.sh")
	writeFile(t, script, fastfetchScript(info, theme, ffdir, append(fastfetchUserConfigs[:2:2], sys)), 0o644)
	if s := fastfetchLogin; !strings.Contains(s, FastfetchDir) ||
		!strings.Contains(s, "/etc/fastfetch/config.jsonc") || !strings.Contains(s, ThemeFile) || !strings.Contains(s, InfoFile) {
		t.Errorf("fastfetchLogin:\n%s", s)
	}
	shells := []string{"bash"}
	if _, err := exec.LookPath("dash"); err == nil {
		shells = append(shells, "dash") // POSIX: a login shell of the user's
	}
	run := func(sh, flag, cmdline string, env ...string) string {
		t.Helper()
		var cmd *exec.Cmd
		if sh == "bash" {
			cmd = exec.Command("bash", "--norc", "--noprofile", flag, cmdline)
		} else {
			cmd = exec.Command(sh, flag, cmdline)
		}
		cmd.Env = append([]string{"PATH=" + bin + ":/usr/bin:/bin", "HOME=" + home, "ENV="}, env...)
		out, err := cmd.Output() // stdin is /dev/null
		if err != nil {
			t.Fatalf("%s %s %q: %v %s", sh, flag, cmdline, err, out)
		}
		return string(out)
	}
	ssh := "SSH_TTY=/dev/pts/0"
	twice := ". " + script + "; . " + script
	for _, sh := range shells {
		if got := run(sh, "-ic", twice, ssh); got != "FETCH -c "+dark+"\n" {
			t.Errorf("%s: ssh login: %q, want it once, dark", sh, got)
		}
		for _, env := range [][]string{nil, {ssh, "TMUX=x"}, {ssh, "VMCHAMP_GREETED=1"}} {
			if got := run(sh, "-ic", twice, env...); got != "" {
				t.Errorf("%s: %v: %q, want nothing", sh, env, got)
			}
		}
		if got := run(sh, "-c", ". "+script+` >/dev/null; echo "g=$VMCHAMP_GREETED"`, ssh); got != "g=\n" {
			t.Errorf("%s: non-interactive: %q, want it ungreeted", sh, got)
		}
	}

	// Theme order: info, VMCHAMP_THEME, the remembered one, dark.
	for _, c := range []struct {
		info, theme string
		env         []string
		want        string
	}{
		{"name=x\ntheme=light\n", "", nil, light},
		{"theme=dark\n", "light\n", []string{"VMCHAMP_THEME=light"}, dark},
		{"theme=\n", "dark\n", []string{"VMCHAMP_THEME=light"}, light},
		{"", "light\n", []string{"VMCHAMP_THEME=bogus"}, light},
		{"", "", nil, dark},
	} {
		os.Remove(info)
		os.Remove(theme)
		if c.info != "" {
			writeFile(t, info, c.info, 0o644)
		}
		if c.theme != "" {
			writeFile(t, theme, c.theme, 0o644)
		}
		for _, sh := range shells {
			if got := run(sh, "-ic", ". "+script, append([]string{ssh}, c.env...)...); got != "FETCH -c "+c.want+"\n" {
				t.Errorf("%s: info %q theme %q %v: %q, want %s", sh, c.info, c.theme, c.env, got, c.want)
			}
		}
	}
	os.Remove(info)
	os.Remove(theme)

	// A config of the user's: plain fastfetch, which reads it.
	for _, f := range []string{
		filepath.Join(home, ".config", "fastfetch", "config.jsonc"),
		filepath.Join(dir, "xdg", "fastfetch", "config.jsonc"),
		sys,
	} {
		writeFile(t, f, "{}", 0o644)
		for _, sh := range shells {
			if got := run(sh, "-ic", ". "+script, ssh, "XDG_CONFIG_HOME="+filepath.Join(dir, "xdg")); got != "FETCH \n" {
				t.Errorf("%s: with %s: %q, want plain fastfetch", sh, f, got)
			}
		}
		os.Remove(f)
	}
	// The week's dots: the day's logo file with them, when it is there
	// (a machine set up before has none: the config's own logo).
	dots := filepath.Join(ffdir, "cup-5.txt")
	writeFile(t, dots, "x", 0o644)
	for _, sh := range shells {
		if got := run(sh, "-ic", ". "+script, ssh); got != "FETCH -c "+dark+" --file "+dots+"\n" {
			t.Errorf("%s: with the dots file: %q", sh, got)
		}
	}
	os.Remove(dots)
	// The logo of the login's day: Christmas Eve's gift, dark and light.
	gift := filepath.Join(ffdir, "gift.jsonc")
	writeFile(t, gift, "{}", 0o644)
	writeFile(t, filepath.Join(ffdir, "gift-light.jsonc"), "{}", 0o644)
	for _, sh := range shells {
		if got := run(sh, "-ic", ". "+script, ssh, "FAKE_DATE=4 4 12 24"); got != "FETCH -c "+gift+"\n" {
			t.Errorf("%s: 24.12.: %q", sh, got)
		}
		if got := run(sh, "-ic", ". "+script, ssh, "FAKE_DATE=4 4 12 24", "VMCHAMP_THEME=light"); got != "FETCH -c "+filepath.Join(ffdir, "gift-light.jsonc")+"\n" {
			t.Errorf("%s: 24.12., light: %q", sh, got)
		}
		// Its variables do not stay in the login shell.
		if got := run(sh, "-ic", ". "+script+` >/dev/null; set | grep -c '^__vmchamp' || :`, ssh); got != "0\n" {
			t.Errorf("%s: left variables: %q", sh, got)
		}
	}
	// A logo without its config (a machine older than the logo): plain.
	if got := run("bash", "-ic", ". "+script, ssh, "FAKE_DATE=1 1 10 31"); got != "FETCH \n" {
		t.Errorf("without the day's config: %q", got)
	}
	// No vmchamp config yet: plain.
	os.Remove(dark)
	if got := run("bash", "-ic", ". "+script, ssh); got != "FETCH \n" {
		t.Errorf("without vmchamp's config: %q", got)
	}
}
