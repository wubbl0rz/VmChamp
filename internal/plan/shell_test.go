package plan

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/wubbl0rz/VmChamp/internal/project"
)

// Every distro's base installs vmchamp's bashrc, the prompt in its
// bash.d, the repair script with the package manager's hook, and runs
// it; Debian, Ubuntu and Arch get the line in /etc/bash.bashrc (by the
// repair script), Fedora and AlmaLinux /etc/profile.d/vmchamp.sh and
// no change of /etc/bashrc.
func TestShellStep(t *testing.T) {
	hooks := map[string]string{
		"debian": dpkgHookFile, "debian-oldstable": dpkgHookFile, "debian-testing": dpkgHookFile, "debian-sid": dpkgHookFile,
		"ubuntu": dpkgHookFile, "ubuntu24": dpkgHookFile, "ubuntu22": dpkgHookFile,
		"arch": pacmanPost, "cachyos": pacmanPost,
		"fedora": dnf5HookFile, "fedora-rawhide": dnf5HookFile,
		"alma8": dnf4ConfFile, "alma9": dnf4ConfFile, "alma10": dnf4ConfFile,
	}
	for _, d := range slices.Concat(Distros, MoreDistros) {
		for _, vm := range []bool{false, true} {
			base, _ := BaseDockerfile(&project.Project{Dir: "/p", Name: "p", User: "max", UID: 1000, GID: 1000}, d, Host{}, vm)
			step := shellStep(d)
			if !strings.Contains(base, step) {
				t.Errorf("%s: no shell step:\n%s", d.Name, base)
			}
			for _, w := range []string{"> " + BashrcFile + ";", "> " + PromptFile + ";", "> " + RepairFile + ";", "> " + hooks[d.Name] + ";", "; " + RepairFile + "\n"} {
				if !strings.Contains(step, w) {
					t.Errorf("%s: the shell step lacks %q:\n%s", d.Name, w, step)
				}
			}
			el := strings.HasPrefix(d.Name, "fedora") || strings.HasPrefix(d.Name, "alma")
			if el != (d.sysBashrc == "") || el != strings.Contains(step, "> "+profileFile+";") || strings.Contains(step, "/etc/bashrc") {
				t.Errorf("%s: sysBashrc %q, profile.d:\n%s", d.Name, d.sysBashrc, step)
			}
			if !el && d.sysBashrc != "/etc/bash.bashrc" {
				t.Errorf("%s: sysBashrc %q", d.Name, d.sysBashrc)
			}
		}
	}
	if !strings.Contains(Setup(Machine{User: "u", PubKey: "k"}), "\n"+repairSetup+"\n") {
		t.Error("Setup does not run the repair script")
	}
}

// bashrcDir is a dir with BashrcFile's script for a bash.d there (the
// snippets: name and content) and profileFile's for that bashrc.
func bashrcDir(t *testing.T, snippets map[string]string) (dir, bashrc, profile string) {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	dir = t.TempDir()
	bd := filepath.Join(dir, "bash.d")
	if err := os.MkdirAll(bd, 0o755); err != nil {
		t.Fatal(err)
	}
	for n, s := range snippets {
		if err := os.WriteFile(filepath.Join(bd, n), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	bashrc = filepath.Join(dir, "bashrc")
	profile = filepath.Join(dir, "profile.sh")
	r := strings.NewReplacer(BashDir, bd, BashrcFile, bashrc)
	if err := os.WriteFile(bashrc, []byte(r.Replace(bashrcScript)), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profile, []byte(r.Replace(strings.Join(profileScript, "\n")+"\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir, bashrc, profile
}

func runShell(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "TERM=dumb"}
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%v: %v %s", args, err, out)
	}
	return string(out)
}

// vmchamp's bashrc sources the snippets of bash.d, sorted, .sh only,
// once however often it is sourced, only in an interactive bash; a
// child bash sources them again. The profile.d file sources it in an
// interactive bash only, and is harmless in sh.
func TestBashrc(t *testing.T) {
	dir, bashrc, profile := bashrcDir(t, map[string]string{
		"50-b.sh":  "order+=b\n",
		"10-a.sh":  "order+=a\n",
		"90-c.txt": "order+=c\n",
	})
	if got := runShell(t, dir, "bash", "--norc", "--noprofile", "-i", "-c", `. "$1"; . "$1"; echo "$order"`, "bash", bashrc); got != "ab\n" {
		t.Errorf("interactive: %q", got)
	}
	if got := runShell(t, dir, "bash", "--norc", "--noprofile", "-c", `. "$1"; echo "[$order]"`, "bash", bashrc); got != "[]\n" {
		t.Errorf("not interactive: %q", got)
	}
	if got := runShell(t, dir, "bash", "--norc", "--noprofile", "-i", "-c", `. "$1"; bash --norc --noprofile -i -c '. "$1"; echo "$order"' bash "$1"`, "bash", bashrc); got != "ab\n" {
		t.Errorf("a child bash: %q", got)
	}
	if got := runShell(t, dir, "bash", "--norc", "--noprofile", "-i", "-c", `. "$1"; echo "$order"`, "bash", profile); got != "ab\n" {
		t.Errorf("profile.d, interactive: %q", got)
	}
	if got := runShell(t, dir, "bash", "--norc", "--noprofile", "-c", `. "$1"; echo "[$order]"`, "bash", profile); got != "[]\n" {
		t.Errorf("profile.d, not interactive: %q", got)
	}
	if _, err := exec.LookPath("sh"); err == nil {
		if got := runShell(t, dir, "sh", "-ic", `. "$1"; echo ok`, "sh", profile); got != "ok\n" {
			t.Errorf("profile.d in sh: %q", got)
		}
	}
}

// repairEnv is a dir standing for the machine's root for d's repair
// script (its /etc and /usr/bin under the dir), the dir of its PATH,
// and how to run it.
func repairEnv(t *testing.T, d *Distro) (root, bin string, run func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	root = t.TempDir()
	bin = filepath.Join(root, "bin")
	for _, p := range []string{bin, filepath.Join(root, "etc"), filepath.Join(root, "usr/bin")} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Only these of the host's: not its podman, setcap or getcap.
	for _, c := range []string{"grep", "tail", "cat", "rm", "chmod"} {
		p, err := exec.LookPath(c)
		if err != nil {
			t.Skip(err)
		}
		if err := os.Symlink(p, filepath.Join(bin, c)); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.NewReplacer("f=/etc/", "f="+root+"/etc/", "/usr/bin/new", root+"/usr/bin/new").Replace(repairScript(d))
	run = func(args ...string) string {
		t.Helper()
		cmd := exec.Command("sh", append([]string{"-c", script, "repair"}, args...)...)
		cmd.Env = []string{"PATH=" + bin}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("repair %v: %v %s", args, err, out)
		}
		return string(out)
	}
	return root, bin, run
}

func readOr(f string) string {
	b, err := os.ReadFile(f)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

// The repair script puts vmchamp's line back into /etc/bash.bashrc,
// once; --pre takes it out, leaving the file as the package shipped it;
// a file without a last newline gets one first; a missing file gets the
// line. Quiet, exit 0. On Fedora it leaves the bashrcs alone.
func TestRepairBashrc(t *testing.T) {
	const shipped = "# System-wide .bashrc file\n[ -z \"${PS1-}\" ] && return\nPS1='\\u@\\h:\\w\\$ '\n"
	root, _, run := repairEnv(t, Debian)
	f := filepath.Join(root, "etc/bash.bashrc")
	if err := os.WriteFile(f, []byte(shipped), 0o644); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if out := run(); out != "" {
			t.Errorf("run %d: output %q", i, out)
		}
		if got := readOr(f); got != shipped+bashrcLine+"\n" {
			t.Errorf("run %d: %q", i, got)
		}
	}
	for i := range 2 {
		if out := run("--pre"); out != "" {
			t.Errorf("--pre %d: output %q", i, out)
		}
		if got := readOr(f); got != shipped {
			t.Errorf("--pre %d: %q, want the shipped file", i, got)
		}
	}
	// A new package's file (no last newline) is back with the line.
	if err := os.WriteFile(f, []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	run()
	if got := readOr(f); got != "new\n"+bashrcLine+"\n" {
		t.Errorf("no last newline: %q", got)
	}
	os.Remove(f)
	run()
	if got := readOr(f); got != bashrcLine+"\n" {
		t.Errorf("missing: %q", got)
	}

	root, _, run = repairEnv(t, Fedora)
	for _, n := range []string{"bashrc", "bash.bashrc"} {
		if err := os.WriteFile(filepath.Join(root, "etc", n), []byte(shipped), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	run()
	run("--pre")
	for _, n := range []string{"bashrc", "bash.bashrc"} {
		if got := readOr(filepath.Join(root, "etc", n)); got != shipped {
			t.Errorf("fedora: /etc/%s changed: %q", n, got)
		}
	}
	for _, d := range []*Distro{Fedora, Alma10, Alma8} {
		if strings.Contains(repairScript(d), "bashrc") && strings.Contains(repairScript(d), "f=/etc/") {
			t.Errorf("%s: the repair script touches a bashrc", d.Name)
		}
	}
}

// The repair script's newuidmap and newgidmap: on Debian setuid root
// becomes file capabilities (setcap first; if it fails they stay setuid,
// said on stderr, exit 0); on Fedora, with Podman there, ones with
// neither get the capabilities back, without Podman they are left as
// they are; nothing to do: no output.
func TestRepairUidmap(t *testing.T) {
	for _, d := range []*Distro{Debian, Fedora} {
		t.Run(d.Name, func(t *testing.T) {
			root, bin, run := repairEnv(t, d)
			usr := filepath.Join(root, "usr/bin")
			log := filepath.Join(root, "log")
			tool := func(name, s string) {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+s), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			setcap := func(rc string) { tool("setcap", "echo \"setcap $*\" >> "+log+"\nexit "+rc+"\n") }
			caps := map[string]string{} // getcap's answer per file
			getcap := func() {
				s := "case $1 in\n"
				for f, c := range caps {
					s += "*" + f + ") echo \"$1 " + c + "\" ;;\n"
				}
				tool("getcap", s+"esac\n")
			}
			mode := func(n string) os.FileMode {
				fi, err := os.Stat(filepath.Join(usr, n))
				if err != nil {
					t.Fatal(err)
				}
				return fi.Mode()
			}
			mk := func(m os.FileMode) {
				for _, n := range []string{"newuidmap", "newgidmap"} {
					f := filepath.Join(usr, n)
					if err := os.WriteFile(f, nil, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Chmod(f, m); err != nil {
						t.Fatal(err)
					}
				}
			}
			setcap("0")
			getcap()
			if out := run(); out != "" || readOr(log) != "<missing>" {
				t.Errorf("without uidmap: %q, setcap %q", out, readOr(log))
			}
			want := "setcap cap_setuid=ep " + usr + "/newuidmap\nsetcap cap_setgid=ep " + usr + "/newgidmap\n"
			if d.uidmapCaps {
				mk(0o755 | os.ModeSetuid)
				setcap("1")
				if out := run(); strings.Count(out, "stays setuid root") != 2 || mode("newuidmap")&os.ModeSetuid == 0 {
					t.Errorf("setcap failing: %q %v", out, mode("newuidmap"))
				}
				os.Remove(log)
				setcap("0")
				if out := run(); out != "" {
					t.Errorf("output %q", out)
				}
				if got := readOr(log); got != want {
					t.Errorf("setcap: %q, want %q", got, want)
				}
				for _, n := range []string{"newuidmap", "newgidmap"} {
					if m := mode(n); m != 0o755 {
						t.Errorf("%s: %v", n, m)
					}
				}
				return
			}
			// Fedora: setuid stays as it is; neither: only with Podman.
			mk(0o755 | os.ModeSetuid)
			tool("podman", "exit 0\n")
			if out := run(); out != "" || readOr(log) != "<missing>" || mode("newuidmap")&os.ModeSetuid == 0 {
				t.Errorf("setuid: %q, setcap %q", out, readOr(log))
			}
			mk(0o755)
			os.Remove(filepath.Join(bin, "podman"))
			if out := run(); out != "" || readOr(log) != "<missing>" {
				t.Errorf("without podman: %q, setcap %q", out, readOr(log))
			}
			tool("podman", "exit 0\n")
			if out := run(); out != "" || readOr(log) != want {
				t.Errorf("with podman: %q, setcap %q", out, readOr(log))
			}
			os.Remove(log)
			caps["newuidmap"], caps["newgidmap"] = "cap_setuid=ep", "cap_setgid=ep"
			getcap()
			if out := run(); out != "" || readOr(log) != "<missing>" {
				t.Errorf("with the capabilities: %q, setcap %q", out, readOr(log))
			}
			setcap("1")
			delete(caps, "newgidmap")
			getcap()
			if out := run(); !strings.Contains(out, "newgidmap has neither the setuid bit nor file capabilities") {
				t.Errorf("setcap failing: %q", out)
			}
		})
	}
}
