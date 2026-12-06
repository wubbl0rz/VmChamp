package guest

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// envValue is the value of name in env, the last one counting (as
// exec.Cmd takes it).
func envValue(env []string, name string) string {
	v := ""
	for _, e := range env {
		if s, ok := strings.CutPrefix(e, name+"="); ok {
			v = s
		}
	}
	return v
}

// Every command apply runs, and every query, has a HOME and GNUPGHOME
// of its own (not the user's, not under /home or /root), the same for
// the run, gone after it; a dry run too.
func TestApplyPrivateHome(t *testing.T) {
	t.Setenv("HOME", "/home/someone")
	t.Setenv("GNUPGHOME", "")
	for _, dry := range []bool{false, true} {
		fakeRoot(t, nil)
		fs := &fakeSystem{installed: map[string]bool{}}
		fs.fake(t)
		run, query := runCmd, queryCmd
		var homes []string
		check := func(argv []string, env []string) {
			e := cmdEnv(env...)
			h, g := envValue(e, "HOME"), envValue(e, "GNUPGHOME")
			if h == "" || h == "/home/someone" || strings.HasPrefix(h, "/home/") || strings.HasPrefix(h, "/root") || g != filepath.Join(h, "gnupg") {
				t.Errorf("dry %v: %q has HOME %q GNUPGHOME %q", dry, argv, h, g)
			}
			if fi, err := os.Stat(g); err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("dry %v: GNUPGHOME %s: %v %v", dry, g, fi, err)
			}
			homes = append(homes, h)
		}
		runCmd = func(w io.Writer, env []string, argv ...string) error {
			check(argv, env)
			return run(w, env, argv...)
		}
		queryCmd = func(argv ...string) ([]byte, error) {
			check(argv, nil)
			return query(argv...)
		}
		c, _ := Catalog()
		p, err := Resolve(c, []string{"docker"}, Target{ID: "fedora", VersionID: "46", Systemd: true, PM: "dnf"})
		if err != nil {
			t.Fatal(err)
		}
		p.Groups = nil
		var out bytes.Buffer
		if err := apply(&out, p, InstallOptions{DryRun: dry}); err != nil {
			t.Fatalf("dry %v: %v\n%s", dry, err, out.String())
		}
		if len(homes) == 0 || slices.ContainsFunc(homes, func(h string) bool { return h != homes[0] }) {
			t.Errorf("dry %v: homes %q", dry, homes)
		}
		if len(homes) > 0 {
			if _, err := os.Stat(homes[0]); !os.IsNotExist(err) {
				t.Errorf("dry %v: %s left: %v", dry, homes[0], err)
			}
		}
		if homeEnv != nil {
			t.Errorf("dry %v: homeEnv left %q", dry, homeEnv)
		}
	}
}

// What a command (gpg, say) keeps in its HOME or GNUPGHOME lands in the
// private dir, and goes with it.
func TestRunCmdPrivateHome(t *testing.T) {
	user := t.TempDir()
	t.Setenv("HOME", user)
	done, err := privateHome()
	if err != nil {
		t.Fatal(err)
	}
	h := envValue(homeEnv, "HOME")
	var out bytes.Buffer
	if err := runCmd(&out, []string{"X=1"}, "/bin/sh", "-c", `touch "$HOME/.dot" "$GNUPGHOME/pubring.kbx" && echo "$X"`); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	if out.String() != "1\n" {
		t.Errorf("output %q", out.String())
	}
	for _, f := range []string{".dot", "gnupg/pubring.kbx"} {
		if _, err := os.Stat(filepath.Join(h, f)); err != nil {
			t.Error(err)
		}
	}
	if ents, _ := os.ReadDir(user); len(ents) != 0 {
		t.Errorf("the user's home got %v", ents)
	}
	done()
	if _, err := os.Stat(h); !os.IsNotExist(err) {
		t.Errorf("%s left: %v", h, err)
	}
}
